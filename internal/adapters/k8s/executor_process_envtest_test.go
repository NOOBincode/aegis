//go:build integration && process_recovery

package k8s

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/controller"
	"github.com/aegis-dev/aegis/internal/harness"
)

const (
	processRecoveryBinaryEnv   = "AEGIS_CONTROLLER_BIN"
	processRecoveryEvidenceEnv = "AEGIS_PROCESS_RECOVERY_EVIDENCE_DIR"
	processRecoveryCRName      = "cr-process-recovery"
	processRecoveryFinalizer   = "aegis.dev/finalizer"
	processRecoveryWaitTimeout = 30 * time.Second
)

type processRecoveryStage string

const (
	processRecoveryDryRun processRecoveryStage = "dry-run"
	processRecoveryApply  processRecoveryStage = "apply"
	processRecoveryVerify processRecoveryStage = "verify"
)

type processRecoveryCase struct {
	name            string
	stage           processRecoveryStage
	finalState      aegisv1.ChangeRequestState
	finalReason     string
	finalReplicas   int32
	expectedApplies int
	requiresR2      bool
}

type processRecoveryRequestKind string

const (
	processRecoveryRequestOther  processRecoveryRequestKind = "other"
	processRecoveryRequestDryRun processRecoveryRequestKind = "dry-run-patch"
	processRecoveryRequestApply  processRecoveryRequestKind = "apply-patch"
	processRecoveryRequestTarget processRecoveryRequestKind = "target-get"
)

type processRecoveryObservation struct {
	kind   processRecoveryRequestKind
	status int
}

type processRecoveryCounts struct {
	dryRunPatches  int
	applyPatches   int
	verifyGets     int
	transportError int
}

type processRecoveryProxy struct {
	stage     processRecoveryStage
	target    string
	url       string
	caPEM     []byte
	server    *http.Server
	transport *http.Transport
	serveDone chan error
	cancel    context.CancelFunc
	done      chan struct{}
	releaseCh chan struct{}
	held      chan processRecoveryObservation

	mu             sync.Mutex
	armed          bool
	recovered      bool
	applyResponded bool
	released       bool
	counts         processRecoveryCounts

	closeOnce sync.Once
	closeErr  error
}

type controllerProcess struct {
	name    string
	cmd     *exec.Cmd
	done    chan struct{}
	waitErr error
	logFile *os.File

	closeOnce sync.Once
	closeErr  error
}

func TestControllerProcessRecoveryEnvtest(t *testing.T) {
	binary := processRecoveryBinary(t)
	clients := startEnvtest(t)
	if clients.config == nil {
		t.Fatal("envtest rest config is required")
	}
	evidenceDir := os.Getenv(processRecoveryEvidenceEnv)
	if evidenceDir == "" {
		evidenceDir = t.TempDir()
	}
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil { //nolint:gosec // test evidence path is script-controlled or t.TempDir
		t.Fatalf("create evidence directory: %v", err)
	}

	tests := []processRecoveryCase{
		{
			name: "dry-run", stage: processRecoveryDryRun,
			finalState: aegisv1.StateRolledBack, finalReason: "before-state-confirmed",
			finalReplicas: 1, expectedApplies: 0,
		},
		{
			name: "apply-r2", stage: processRecoveryApply,
			finalState: aegisv1.StateCommitted, finalReason: "recovered",
			finalReplicas: 2, expectedApplies: 1, requiresR2: true,
		},
		{
			name: "verify-drift", stage: processRecoveryVerify,
			finalState: aegisv1.StateUnknown, finalReason: "outcome-unknown",
			finalReplicas: 3, expectedApplies: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runProcessRecoveryScenario(t, clients, binary, evidenceDir, tc)
		})
	}
}

func processRecoveryBinary(t *testing.T) string {
	t.Helper()
	binary := os.Getenv(processRecoveryBinaryEnv)
	if binary == "" {
		t.Fatalf("%s is required", processRecoveryBinaryEnv)
	}
	absolute, err := filepath.Abs(binary)
	if err != nil {
		t.Fatalf("resolve controller binary: %v", err)
	}
	info, err := os.Stat(absolute) //nolint:gosec // the test explicitly selects its compiled controller binary
	if err != nil {
		t.Fatalf("stat controller binary: %v", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("controller binary is not executable: %s", absolute)
	}
	return absolute
}

func runProcessRecoveryScenario(
	t *testing.T,
	clients envtestClients,
	binary string,
	evidenceDir string,
	tc processRecoveryCase,
) {
	t.Helper()
	ns := createNamespace(t, clients.typed)
	createDeployment(t, clients.typed, ns, 1, true, fieldManager)
	initial := getDeployment(t, clients.typed, ns)
	cr := createProcessRecoveryChangeRequest(t, clients.dynamic, ns, tc.requiresR2)
	var decision *aegisv1.ApprovalDecision
	if tc.requiresR2 {
		decision = createProcessRecoveryApproval(t, clients.dynamic, cr)
	}

	proxy := newProcessRecoveryProxy(t, clients.config, ns, tc.stage)
	kubeconfig := writeProcessRecoveryKubeconfig(t, clients.config, proxy)
	journalPath := filepath.Join(t.TempDir(), "journal.jsonl")
	firstLog := filepath.Join(evidenceDir, ns+"-first-controller.log")
	first := startControllerProcess(t, binary, kubeconfig, journalPath, firstLog)
	waitCtx, waitCancel := context.WithTimeout(t.Context(), processRecoveryWaitTimeout)
	observation, err := proxy.waitHeld(waitCtx, first)
	waitCancel()
	if err != nil {
		t.Fatalf("wait for %s response boundary: %v", tc.stage, err)
	}
	if observation.status < 200 || observation.status >= 300 {
		t.Fatalf("held response status=%d, want success", observation.status)
	}

	heldCR := readProcessRecoveryCR(t, clients.dynamic, ns)
	assertProcessRecoveryExecuting(t, heldCR, cr.UID, tc.requiresR2)
	heldDeployment := getDeployment(t, clients.typed, ns)
	assertProcessRecoveryHeldDeployment(t, tc.stage, initial, heldDeployment)
	expectedFinalRV := heldDeployment.ResourceVersion

	firstExit := killControllerProcess(t, first)
	proxy.release()
	preRestartEvents := verifyProcessRecoveryJournal(t, journalPath)
	if len(preRestartEvents) == 0 {
		t.Fatal("journal is empty before restart")
	}
	if tc.requiresR2 && !hasProcessRecoveryJournalEvent(preRestartEvents, harness.EventApproval, "") {
		t.Fatal("R2 approval event was not persisted before restart")
	}

	if tc.stage == processRecoveryVerify {
		drifted := driftProcessRecoveryDeployment(t, clients.typed, ns)
		if drifted.UID != heldDeployment.UID || drifted.ResourceVersion == heldDeployment.ResourceVersion {
			t.Fatalf("invalid third-party drift identity: before=%+v after=%+v", heldDeployment, drifted)
		}
		expectedFinalRV = drifted.ResourceVersion
	}

	secondLog := filepath.Join(evidenceDir, ns+"-recovered-controller.log")
	second := startControllerProcess(t, binary, kubeconfig, journalPath, secondLog)
	finalCR := waitForProcessRecoveryState(t, clients.dynamic, ns, tc.finalState, second)
	finalDeployment := getDeployment(t, clients.typed, ns)
	assertProcessRecoveryFinal(t, tc, finalCR, initial, finalDeployment, expectedFinalRV)

	deleteProcessRecoveryCR(t, clients.dynamic, ns, cr.UID, tc.finalState, second)
	if decision != nil {
		deleteProcessRecoveryApproval(t, clients.dynamic, decision, second)
	}
	secondExit := killControllerProcess(t, second)
	postRecoveryEvents := verifyProcessRecoveryJournal(t, journalPath)
	if len(postRecoveryEvents) <= len(preRestartEvents) {
		t.Fatalf("journal did not advance across restart: before=%d after=%d", len(preRestartEvents), len(postRecoveryEvents))
	}
	if !hasProcessRecoveryJournalEvent(postRecoveryEvents, harness.EventOpTransition, tc.finalReason) {
		t.Fatalf("missing recovery transition reason %q", tc.finalReason)
	}

	counts := proxy.snapshotCounts()
	if counts.dryRunPatches != 1 || counts.applyPatches != tc.expectedApplies {
		t.Fatalf("patch counts=%+v, want dry-run=1 apply=%d", counts, tc.expectedApplies)
	}
	minimumVerifyGets := 1
	if tc.stage == processRecoveryVerify {
		minimumVerifyGets = 2
	}
	if counts.verifyGets < minimumVerifyGets {
		t.Fatalf("verify GET count=%d, want at least %d", counts.verifyGets, minimumVerifyGets)
	}
	t.Logf(
		"process recovery evidence: scenario=%s first_pid=%d second_pid=%d first_exit=%q second_exit=%q final_state=%s dry_run=%d apply=%d verify=%d cr_uid=%s deployment_uid=%s before_rv=%s after_rv=%s replicas=%d journal_before=%d journal_after=%d",
		tc.name, first.cmd.Process.Pid, second.cmd.Process.Pid, firstExit, secondExit,
		finalCR.Status.State, counts.dryRunPatches, counts.applyPatches, counts.verifyGets,
		cr.UID, finalDeployment.UID, initial.ResourceVersion, finalDeployment.ResourceVersion,
		*finalDeployment.Spec.Replicas, len(preRestartEvents), len(postRecoveryEvents),
	)
}

func createProcessRecoveryChangeRequest(
	t *testing.T,
	client dynamic.Interface,
	ns string,
	requiresR2 bool,
) *aegisv1.ChangeRequest {
	t.Helper()
	cr := &aegisv1.ChangeRequest{
		TypeMeta: metav1.TypeMeta{APIVersion: "aegis.dev/v1alpha1", Kind: "ChangeRequest"},
		ObjectMeta: metav1.ObjectMeta{
			Name: processRecoveryCRName, Namespace: ns,
		},
		Spec: aegisv1.ChangeRequestSpec{
			SessionRef: "process-recovery-session", IdempotencyKey: "process-recovery-" + ns,
			Intent: "scale payments", Source: "human",
			Approval: aegisv1.Approval{Required: requiresR2, Channel: "cli"},
			Operations: []aegisv1.ChangeOperation{{
				Tool: "scale_deployment", RiskLevel: aegisv1.RiskR1,
				Args: map[string]any{
					"namespace": ns, "name": "payments", "replicas": int64(2), "from_replicas": int64(99),
				},
			}},
		},
	}
	if requiresR2 {
		cr.Spec.Operations[0].RiskLevel = aegisv1.RiskR2
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(cr)
	if err != nil {
		t.Fatalf("encode ChangeRequest: %v", err)
	}
	created, err := client.Resource(controller.DefaultGVR).Namespace(ns).Create(
		t.Context(), &unstructured.Unstructured{Object: obj}, metav1.CreateOptions{},
	)
	if err != nil {
		t.Fatalf("create ChangeRequest: %v", err)
	}
	cr.UID = created.GetUID()
	cr.ResourceVersion = created.GetResourceVersion()
	return cr
}

func createProcessRecoveryApproval(
	t *testing.T,
	client dynamic.Interface,
	cr *aegisv1.ChangeRequest,
) *aegisv1.ApprovalDecision {
	t.Helper()
	evidence := sha256.Sum256([]byte("process-recovery-approval:" + string(cr.UID)))
	decision := &aegisv1.ApprovalDecision{
		TypeMeta: metav1.TypeMeta{APIVersion: "aegis.dev/v1alpha1", Kind: "ApprovalDecision"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "decision-process-recovery", Namespace: cr.Namespace,
			Labels: map[string]string{"aegis.dev/change-request": cr.Name},
		},
		Spec: aegisv1.ApprovalDecisionSpec{
			ChangeRequestRef: aegisv1.ApprovalChangeRequestRef{
				Namespace: cr.Namespace, Name: cr.Name, UID: string(cr.UID),
			},
			Approver: "process-recovery-alice", Decision: "Approved", Channel: "cli",
			DecidedAt:    time.Now().UTC().Format(time.RFC3339),
			EvidenceHash: "sha256:" + hex.EncodeToString(evidence[:]),
		},
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(decision)
	if err != nil {
		t.Fatalf("encode ApprovalDecision: %v", err)
	}
	created, err := client.Resource(controller.ApprovalDecisionGVR).Namespace(cr.Namespace).Create(
		t.Context(), &unstructured.Unstructured{Object: obj}, metav1.CreateOptions{},
	)
	if err != nil {
		t.Fatalf("create ApprovalDecision: %v", err)
	}
	decision.UID = created.GetUID()
	decision.ResourceVersion = created.GetResourceVersion()
	if decision.Spec.ChangeRequestRef.UID != string(cr.UID) {
		t.Fatalf("approval UID=%q, want %q", decision.Spec.ChangeRequestRef.UID, cr.UID)
	}
	return decision
}

func newProcessRecoveryProxy(
	t *testing.T,
	baseConfig *rest.Config,
	ns string,
	stage processRecoveryStage,
) *processRecoveryProxy {
	t.Helper()
	cfg := rest.CopyConfig(baseConfig)
	if err := rest.LoadTLSFiles(cfg); err != nil {
		t.Fatalf("load envtest TLS files: %v", err)
	}
	if cfg.Insecure || len(cfg.CAData) == 0 || len(cfg.CertData) == 0 || len(cfg.KeyData) == 0 {
		t.Fatal("envtest must use a CA and client certificate authentication")
	}
	target, err := url.Parse(cfg.Host)
	if err != nil {
		t.Fatalf("parse envtest address: %v", err)
	}
	if target.Scheme != "https" || !isProcessRecoveryLoopback(target.Hostname()) {
		t.Fatalf("envtest upstream must be local HTTPS: %s", target.Redacted())
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(cfg.CAData) {
		t.Fatal("parse envtest CA")
	}
	clientCertificate, err := tls.X509KeyPair(cfg.CertData, cfg.KeyData)
	if err != nil {
		t.Fatalf("parse envtest client certificate: %v", err)
	}

	proxyCAKey, proxyCACert, proxyCAPEM, _ := newCertificateAuthority(t)
	proxyServerCert, proxyServerKey, err := signCertificate(proxyCACert, proxyCAKey, certificateTemplate{
		commonName: "aegis-process-recovery-proxy", serial: time.Now().UnixNano(),
		usages:   []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		dnsNames: []string{"localhost"}, ipAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	})
	if err != nil {
		t.Fatalf("sign proxy certificate: %v", err)
	}
	serverCertificate, err := tls.X509KeyPair(proxyServerCert, proxyServerKey)
	if err != nil {
		t.Fatalf("parse proxy certificate: %v", err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for process recovery proxy: %v", err)
	}

	baseCtx, cancel := context.WithCancel(context.Background())
	proxy := &processRecoveryProxy{
		stage:  stage,
		target: "/apis/apps/v1/namespaces/" + ns + "/deployments/payments",
		url:    "https://" + listener.Addr().String(), caPEM: proxyCAPEM,
		transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSClientConfig: &tls.Config{
				RootCAs: roots, Certificates: []tls.Certificate{clientCertificate}, MinVersion: tls.VersionTLS12,
			},
			ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
			MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second,
		},
		serveDone: make(chan error, 1), cancel: cancel, done: make(chan struct{}),
		releaseCh: make(chan struct{}), held: make(chan processRecoveryObservation, 1), armed: true,
	}
	reverseProxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.SetXForwarded()
		},
		Transport:      proxy.transport,
		ModifyResponse: proxy.beforeDelivery,
		ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, _ error) {
			proxy.mu.Lock()
			proxy.counts.transportError++
			proxy.mu.Unlock()
			http.Error(writer, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		},
	}
	proxy.server = &http.Server{
		Handler: reverseProxy, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{serverCertificate}, ClientCAs: roots,
			ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12,
		},
		BaseContext: func(net.Listener) context.Context { return baseCtx },
	}
	go func() {
		proxy.serveDone <- proxy.server.ServeTLS(listener, "", "")
	}()
	t.Cleanup(func() {
		if err := proxy.close(); err != nil {
			t.Errorf("close process recovery proxy: %v", err)
		}
	})
	return proxy
}

func isProcessRecoveryLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (p *processRecoveryProxy) beforeDelivery(response *http.Response) error {
	kind := processRecoveryRequestKind(response.Request.Method + " " + response.Request.URL.Path)
	switch {
	case response.Request.Method == http.MethodPatch && response.Request.URL.Path == p.target:
		if response.Request.URL.Query().Get("dryRun") == metav1.DryRunAll {
			kind = processRecoveryRequestDryRun
		} else {
			kind = processRecoveryRequestApply
		}
	case response.Request.Method == http.MethodGet && response.Request.URL.Path == p.target:
		kind = processRecoveryRequestTarget
	}

	p.mu.Lock()
	isVerify := kind == processRecoveryRequestTarget &&
		(p.recovered || (p.stage == processRecoveryVerify && p.applyResponded))
	switch kind {
	case processRecoveryRequestDryRun:
		p.counts.dryRunPatches++
	case processRecoveryRequestApply:
		p.counts.applyPatches++
		if response.StatusCode >= 200 && response.StatusCode < 300 {
			p.applyResponded = true
		}
	}
	if isVerify {
		p.counts.verifyGets++
	}
	success := response.StatusCode >= 200 && response.StatusCode < 300
	shouldHold := p.armed && success &&
		((p.stage == processRecoveryDryRun && kind == processRecoveryRequestDryRun) ||
			(p.stage == processRecoveryApply && kind == processRecoveryRequestApply) ||
			(p.stage == processRecoveryVerify && kind == processRecoveryRequestTarget && isVerify))
	p.mu.Unlock()
	if !shouldHold {
		return nil
	}

	p.held <- processRecoveryObservation{kind: kind, status: response.StatusCode}
	select {
	case <-p.releaseCh:
	case <-p.done:
	case <-response.Request.Context().Done():
	}
	return nil
}

func (p *processRecoveryProxy) waitHeld(
	ctx context.Context,
	process *controllerProcess,
) (processRecoveryObservation, error) {
	select {
	case observation := <-p.held:
		return observation, nil
	case <-process.done:
		return processRecoveryObservation{}, fmt.Errorf("controller exited before fault boundary: %v", process.waitErr)
	case <-ctx.Done():
		return processRecoveryObservation{}, fmt.Errorf("wait for held response: %w", ctx.Err())
	}
}

func (p *processRecoveryProxy) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.armed = false
	p.recovered = true
	if !p.released {
		close(p.releaseCh)
		p.released = true
	}
}

func (p *processRecoveryProxy) snapshotCounts() processRecoveryCounts {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts
}

func (p *processRecoveryProxy) close() error {
	p.closeOnce.Do(func() {
		close(p.done)
		p.cancel()
		p.release()
		p.transport.CloseIdleConnections()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := p.server.Shutdown(ctx); err != nil {
			p.closeErr = errors.Join(fmt.Errorf("shutdown proxy: %w", err), p.server.Close())
		}
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case err := <-p.serveDone:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				p.closeErr = errors.Join(p.closeErr, fmt.Errorf("serve proxy: %w", err))
			}
		case <-timer.C:
			p.closeErr = errors.Join(p.closeErr, errors.New("wait for proxy server exit timed out"))
		}
	})
	return p.closeErr
}

func writeProcessRecoveryKubeconfig(
	t *testing.T,
	baseConfig *rest.Config,
	proxy *processRecoveryProxy,
) string {
	t.Helper()
	cfg := rest.CopyConfig(baseConfig)
	if err := rest.LoadTLSFiles(cfg); err != nil {
		t.Fatalf("load envtest client credentials: %v", err)
	}
	config := clientcmdapi.Config{
		Kind: "Config", APIVersion: "v1", CurrentContext: "process-recovery",
		Clusters: map[string]*clientcmdapi.Cluster{
			"envtest": {Server: proxy.url, CertificateAuthorityData: proxy.caPEM},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			"envtest-admin": {ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData},
		},
		Contexts: map[string]*clientcmdapi.Context{
			"process-recovery": {Cluster: "envtest", AuthInfo: "envtest-admin"},
		},
	}
	encoded, err := clientcmd.Write(config)
	if err != nil {
		t.Fatalf("encode controller kubeconfig: %v", err)
	}
	path := filepath.Join(t.TempDir(), "controller.kubeconfig")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write controller kubeconfig: %v", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("chmod controller kubeconfig: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat controller kubeconfig: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("kubeconfig mode=%o, want 600", info.Mode().Perm())
	}
	return path
}

func startControllerProcess(
	t *testing.T,
	binary string,
	kubeconfig string,
	journalPath string,
	logPath string,
) *controllerProcess {
	t.Helper()
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // test evidence log path
	if err != nil {
		t.Fatalf("create controller log: %v", err)
	}
	workDir := filepath.Dir(journalPath)
	command := exec.Command( //nolint:gosec // executes only the compiled test controller without a shell
		binary,
		"--kubeconfig="+kubeconfig,
		"--enable-writes",
		"--journal-path="+journalPath,
		"--resync=1s",
		"--log-level=debug",
	)
	command.Dir = workDir
	command.Env = []string{"HOME=" + workDir}
	command.Stdout = logFile
	command.Stderr = logFile
	if err := command.Start(); err != nil {
		if closeErr := logFile.Close(); closeErr != nil {
			t.Errorf("close controller log after start failure: %v", closeErr)
		}
		t.Fatalf("start controller process: %v", err)
	}
	process := &controllerProcess{
		name: filepath.Base(logPath), cmd: command, done: make(chan struct{}), logFile: logFile,
	}
	go func() {
		process.waitErr = command.Wait()
		close(process.done)
	}()
	t.Cleanup(func() {
		if err := process.stop(); err != nil {
			t.Errorf("stop %s: %v", process.name, err)
		}
	})
	t.Logf("started real controller process: name=%s pid=%d", process.name, command.Process.Pid)
	return process
}

func (p *controllerProcess) wait(timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.done:
		return nil
	case <-timer.C:
		return fmt.Errorf("wait for controller pid %d: timeout", p.cmd.Process.Pid)
	}
}

func (p *controllerProcess) closeLog() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.logFile.Close()
	})
	return p.closeErr
}

func (p *controllerProcess) stop() error {
	select {
	case <-p.done:
		return p.closeLog()
	default:
	}
	if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return errors.Join(fmt.Errorf("kill controller: %w", err), p.closeLog())
	}
	return errors.Join(p.wait(10*time.Second), p.closeLog())
}

func killControllerProcess(t *testing.T, process *controllerProcess) string {
	t.Helper()
	select {
	case <-process.done:
		t.Fatalf("controller exited before SIGKILL: %v", process.waitErr)
	default:
	}
	if err := process.cmd.Process.Kill(); err != nil {
		t.Fatalf("send SIGKILL to controller pid %d: %v", process.cmd.Process.Pid, err)
	}
	if err := process.wait(10 * time.Second); err != nil {
		t.Fatalf("reap controller process: %v", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(process.waitErr, &exitErr) {
		t.Fatalf("controller wait error=%v, want SIGKILL exit", process.waitErr)
	}
	if exitErr.ExitCode() != -1 {
		t.Fatalf("controller exit code=%d, want signal termination", exitErr.ExitCode())
	}
	if err := process.closeLog(); err != nil {
		t.Fatalf("close controller log: %v", err)
	}
	return fmt.Sprintf("exit_code=%d wait=%v", exitErr.ExitCode(), process.waitErr)
}

func assertProcessRecoveryExecuting(t *testing.T, cr *aegisv1.ChangeRequest, uid types.UID, requiresR2 bool) {
	t.Helper()
	if cr.UID != uid || cr.Status.State != aegisv1.StateExecuting {
		t.Fatalf("held CR uid=%s state=%s, want uid=%s Executing", cr.UID, cr.Status.State, uid)
	}
	if !slices.Contains(cr.Finalizers, processRecoveryFinalizer) {
		t.Fatalf("CR finalizer missing before kill: %+v", cr.Finalizers)
	}
	if len(cr.Status.OperationEvidence) != 1 {
		t.Fatalf("held evidence=%+v, want one operation", cr.Status.OperationEvidence)
	}
	evidence := cr.Status.OperationEvidence[0]
	if evidence.Before == nil || evidence.Desired == nil || evidence.After != nil {
		t.Fatalf("held evidence must have before/desired and no after: %+v", evidence)
	}
	assertPayloadReplicas(t, evidence.Before.Payload, 1)
	assertPayloadReplicas(t, evidence.Desired.Payload, 2)
	if requiresR2 {
		approval := cr.Status.Approval
		if !approval.Required || approval.State != "Approved" || approval.Approver != "process-recovery-alice" {
			t.Fatalf("R2 approval was not consumed before execution: %+v", approval)
		}
	}
}

func assertProcessRecoveryHeldDeployment(
	t *testing.T,
	stage processRecoveryStage,
	initial *appsv1.Deployment,
	held *appsv1.Deployment,
) {
	t.Helper()
	if held.UID != initial.UID || held.Spec.Replicas == nil {
		t.Fatalf("held deployment identity=%s replicas=%+v", held.UID, held.Spec.Replicas)
	}
	switch stage {
	case processRecoveryDryRun:
		if *held.Spec.Replicas != 1 || held.ResourceVersion != initial.ResourceVersion {
			t.Fatalf("dry-run changed target: initial_rv=%s held_rv=%s replicas=%d",
				initial.ResourceVersion, held.ResourceVersion, *held.Spec.Replicas)
		}
	case processRecoveryApply, processRecoveryVerify:
		if *held.Spec.Replicas != 2 || held.ResourceVersion == initial.ResourceVersion {
			t.Fatalf("apply did not reach desired state: initial_rv=%s held_rv=%s replicas=%d",
				initial.ResourceVersion, held.ResourceVersion, *held.Spec.Replicas)
		}
	default:
		t.Fatalf("unknown process recovery stage %q", stage)
	}
}

func driftProcessRecoveryDeployment(t *testing.T, client kubernetes.Interface, ns string) *appsv1.Deployment {
	t.Helper()
	deployment := getDeployment(t, client, ns)
	replicas := int32(3)
	deployment.Spec.Replicas = &replicas
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	updated, err := client.AppsV1().Deployments(ns).Update(
		ctx, deployment, metav1.UpdateOptions{FieldManager: "third-party-process-recovery"},
	)
	if err != nil {
		t.Fatalf("inject third-party drift: %v", err)
	}
	return updated
}

func assertProcessRecoveryFinal(
	t *testing.T,
	tc processRecoveryCase,
	cr *aegisv1.ChangeRequest,
	initial *appsv1.Deployment,
	deployment *appsv1.Deployment,
	expectedRV string,
) {
	t.Helper()
	if cr.Status.State != tc.finalState {
		t.Fatalf("final state=%s, want %s", cr.Status.State, tc.finalState)
	}
	if deployment.UID != initial.UID || deployment.ResourceVersion != expectedRV || deployment.Spec.Replicas == nil {
		t.Fatalf("final deployment uid=%s rv=%s replicas=%+v, want uid=%s rv=%s",
			deployment.UID, deployment.ResourceVersion, deployment.Spec.Replicas, initial.UID, expectedRV)
	}
	if *deployment.Spec.Replicas != tc.finalReplicas {
		t.Fatalf("final replicas=%d, want %d", *deployment.Spec.Replicas, tc.finalReplicas)
	}
	if !slices.Contains(cr.Finalizers, processRecoveryFinalizer) {
		t.Fatalf("finalizer missing before normal deletion: %+v", cr.Finalizers)
	}
	if len(cr.Status.OperationEvidence) != 1 {
		t.Fatalf("final evidence=%+v, want one operation", cr.Status.OperationEvidence)
	}
	evidence := cr.Status.OperationEvidence[0]
	if evidence.Before == nil || evidence.Desired == nil || evidence.After == nil {
		t.Fatalf("incomplete final evidence: %+v", evidence)
	}
	assertPayloadReplicas(t, evidence.Before.Payload, 1)
	assertPayloadReplicas(t, evidence.Desired.Payload, 2)
	assertPayloadReplicas(t, evidence.After.Payload, int64(tc.finalReplicas))
	initialSnapshot, err := snapshotDeployment(initial)
	if err != nil {
		t.Fatalf("snapshot initial deployment: %v", err)
	}
	finalSnapshot, err := snapshotDeployment(deployment)
	if err != nil {
		t.Fatalf("snapshot final deployment: %v", err)
	}
	if evidence.Before.UID != initialSnapshot.UID ||
		evidence.Before.ResourceVersion != initialSnapshot.ResourceVersion ||
		evidence.Before.ObjectHash != initialSnapshot.ObjectHash {
		t.Fatalf("before evidence does not match initial object: evidence=%+v actual=%+v", evidence.Before, initialSnapshot)
	}
	if evidence.After.UID != finalSnapshot.UID ||
		evidence.After.ResourceVersion != finalSnapshot.ResourceVersion ||
		evidence.After.ObjectHash != finalSnapshot.ObjectHash {
		t.Fatalf("after evidence does not match final object: evidence=%+v actual=%+v", evidence.After, finalSnapshot)
	}
	if evidence.Desired.FieldManager != fieldManager || evidence.Desired.PatchType != string(types.ApplyPatchType) {
		t.Fatalf("desired evidence contract=%+v", evidence.Desired)
	}
	assertEvidenceHasNoSecrets(t, cr)

	switch tc.stage {
	case processRecoveryDryRun:
		if !evidence.Before.Matches(evidence.After) || cr.Status.ExecutedOps != 0 {
			t.Fatalf("dry-run recovery wrote or miscounted target: evidence=%+v executed=%d", evidence, cr.Status.ExecutedOps)
		}
		if cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "not-required" {
			t.Fatalf("dry-run recovery rollback=%+v, want no inverse", cr.Status.Rollback)
		}
	case processRecoveryApply:
		if cr.Status.ExecutedOps != 1 || !cr.Status.Verification.Healthy {
			t.Fatalf("apply recovery executed=%d verification=%+v", cr.Status.ExecutedOps, cr.Status.Verification)
		}
		if cr.Status.Approval.State != "Approved" || cr.Status.Approval.Approver != "process-recovery-alice" {
			t.Fatalf("apply recovery lost R2 approval: %+v", cr.Status.Approval)
		}
	case processRecoveryVerify:
		if cr.Status.Verification.Healthy || cr.Status.Rollback.Attempted {
			t.Fatalf("drift recovery must remain unknown without rollback: verification=%+v rollback=%+v",
				cr.Status.Verification, cr.Status.Rollback)
		}
		for _, condition := range cr.Status.Conditions {
			if condition.Type == "Committed" && condition.Status == metav1.ConditionTrue {
				t.Fatalf("drift recovery was falsely committed: %+v", condition)
			}
		}
	}
}

func readProcessRecoveryCR(t *testing.T, client dynamic.Interface, ns string) *aegisv1.ChangeRequest {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cr, err := getProcessRecoveryCR(ctx, client, ns)
	if err != nil {
		t.Fatalf("read ChangeRequest: %v", err)
	}
	return cr
}

func getProcessRecoveryCR(
	ctx context.Context,
	client dynamic.Interface,
	ns string,
) (*aegisv1.ChangeRequest, error) {
	obj, err := client.Resource(controller.DefaultGVR).Namespace(ns).Get(
		ctx, processRecoveryCRName, metav1.GetOptions{},
	)
	if err != nil {
		return nil, fmt.Errorf("get ChangeRequest: %w", err)
	}
	cr := &aegisv1.ChangeRequest{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, cr); err != nil {
		return nil, fmt.Errorf("decode ChangeRequest: %w", err)
	}
	return cr, nil
}

func waitForProcessRecoveryState(
	t *testing.T,
	client dynamic.Interface,
	ns string,
	want aegisv1.ChangeRequestState,
	process *controllerProcess,
) *aegisv1.ChangeRequest {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), processRecoveryWaitTimeout)
	defer cancel()
	var result *aegisv1.ChangeRequest
	err := waitForProcessRecovery(ctx, process, func(ctx context.Context) (bool, error) {
		cr, err := getProcessRecoveryCR(ctx, client, ns)
		if err != nil {
			return false, err
		}
		if cr.Status.State != want {
			return false, nil
		}
		result = cr
		return true, nil
	})
	if err != nil {
		t.Fatalf("wait for recovered state %s: %v", want, err)
	}
	return result
}

func waitForProcessRecovery(
	ctx context.Context,
	process *controllerProcess,
	condition func(context.Context) (bool, error),
) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		ok, err := condition(ctx)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("condition wait: %w", ctx.Err())
		case <-process.done:
			return fmt.Errorf("controller exited while waiting: %v", process.waitErr)
		case <-ticker.C:
		}
	}
}

func deleteProcessRecoveryCR(
	t *testing.T,
	client dynamic.Interface,
	ns string,
	uid types.UID,
	finalState aegisv1.ChangeRequestState,
	process *controllerProcess,
) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), processRecoveryWaitTimeout)
	defer cancel()
	if finalState == aegisv1.StateUnknown {
		cr, err := getProcessRecoveryCR(ctx, client, ns)
		if err != nil {
			t.Fatalf("read Unknown CR for cleanup: %v", err)
		}
		cr.Status.State = aegisv1.StateAborted
		cr.Status.Abort = aegisv1.Abort{Requested: true, Reason: "test cleanup after Unknown evidence"}
		obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(cr)
		if err != nil {
			t.Fatalf("encode cleanup abort: %v", err)
		}
		if _, err := client.Resource(controller.DefaultGVR).Namespace(ns).UpdateStatus(
			ctx, &unstructured.Unstructured{Object: obj}, metav1.UpdateOptions{},
		); err != nil {
			t.Fatalf("abort Unknown CR for cleanup: %v", err)
		}
	}
	if err := client.Resource(controller.DefaultGVR).Namespace(ns).Delete(
		ctx, processRecoveryCRName, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}},
	); err != nil {
		t.Fatalf("delete test ChangeRequest: %v", err)
	}
	err := waitForProcessRecovery(ctx, process, func(ctx context.Context) (bool, error) {
		_, err := client.Resource(controller.DefaultGVR).Namespace(ns).Get(
			ctx, processRecoveryCRName, metav1.GetOptions{},
		)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("wait for ChangeRequest deletion: %w", err)
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("controller did not remove finalizer normally: %v", err)
	}
}

func deleteProcessRecoveryApproval(
	t *testing.T,
	client dynamic.Interface,
	decision *aegisv1.ApprovalDecision,
	process *controllerProcess,
) {
	t.Helper()
	uid := decision.UID
	ctx, cancel := context.WithTimeout(t.Context(), processRecoveryWaitTimeout)
	defer cancel()
	if err := client.Resource(controller.ApprovalDecisionGVR).Namespace(decision.Namespace).Delete(
		ctx, decision.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid}},
	); err != nil {
		t.Fatalf("delete test ApprovalDecision: %v", err)
	}
	err := waitForProcessRecovery(ctx, process, func(ctx context.Context) (bool, error) {
		_, err := client.Resource(controller.ApprovalDecisionGVR).Namespace(decision.Namespace).Get(
			ctx, decision.Name, metav1.GetOptions{},
		)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		if err != nil {
			return false, fmt.Errorf("wait for ApprovalDecision deletion: %w", err)
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("delete test ApprovalDecision: %v", err)
	}
}

func verifyProcessRecoveryJournal(t *testing.T, path string) []harness.Event {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat journal: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode=%o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path) //nolint:gosec // test-created journal under t.TempDir
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	events, err := harness.Verify(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("verify journal hash chain: %v", err)
	}
	for _, forbidden := range []string{"do-not-store", "PRIVATE_VALUE", "api-key", "process-recovery-" + "session"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("journal contains forbidden test value %q", forbidden)
		}
	}
	return events
}

func hasProcessRecoveryJournalEvent(events []harness.Event, kind harness.EventType, reason string) bool {
	return slices.ContainsFunc(events, func(event harness.Event) bool {
		return event.Type == kind && (reason == "" || event.Reason == reason)
	})
}
