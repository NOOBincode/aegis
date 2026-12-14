//go:build integration

package k8s

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/controller"
	"github.com/aegis-dev/aegis/internal/harness"
	"github.com/aegis-dev/aegis/internal/rollback"
)

type envtestClients struct {
	typed   kubernetes.Interface
	dynamic dynamic.Interface
	config  *rest.Config
}

type countingPlanExecutor struct {
	*ScaleExecutor
	executeCalls  int
	rollbackCalls int
}

func (e *countingPlanExecutor) ExecutePlan(ctx context.Context, plan rollback.ExecutionPlan) error {
	e.executeCalls++
	return e.ScaleExecutor.ExecutePlan(ctx, plan)
}

func (e *countingPlanExecutor) RollbackPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	e.rollbackCalls++
	return e.ScaleExecutor.RollbackPlan(ctx, plan)
}

type checkpointFailureJournal struct {
	journal *harness.Journal
	err     error
}

func (j *checkpointFailureJournal) Append(event harness.Event) error {
	if event.Type == harness.EventCheckpoint {
		return j.err
	}
	return j.journal.Append(event)
}

func TestScalePlanEnvtest(t *testing.T) {
	clients := startEnvtest(t)
	t.Run("ssa evidence", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, fieldManager)
		reconciler, executor, _ := newTestReconciler(t, clients)
		createChangeRequest(t, clients.dynamic, ns, "", nil)
		reconcileTimes(t, reconciler, ns, 2)

		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateCommitted {
			t.Fatalf("state=%s, want Committed", cr.Status.State)
		}
		if got := deploymentReplicas(t, clients.typed, ns); got != 2 || executor.executeCalls != 1 {
			t.Fatalf("replicas=%d executeCalls=%d", got, executor.executeCalls)
		}
		if len(cr.Status.OperationEvidence) != 1 {
			t.Fatalf("evidence=%+v", cr.Status.OperationEvidence)
		}
		evidence := cr.Status.OperationEvidence[0]
		assertPayloadReplicas(t, evidence.Before.Payload, 1)
		assertPayloadReplicas(t, evidence.Desired.Payload, 2)
		assertPayloadReplicas(t, evidence.After.Payload, 2)
		if evidence.Desired.FieldManager != fieldManager || evidence.Desired.PatchType != string(types.ApplyPatchType) {
			t.Fatalf("desired contract=%+v", evidence.Desired)
		}
		if evidence.Before.UID != evidence.After.UID || evidence.Before.ObjectHash == evidence.After.ObjectHash {
			t.Fatalf("unexpected identity/hash: before=%+v after=%+v", evidence.Before, evidence.After)
		}
		deployment := getDeployment(t, clients.typed, ns)
		if !hasApplyManager(deployment, fieldManager) {
			t.Fatalf("missing aegis apply owner: %+v", deployment.ManagedFields)
		}
		assertEvidenceHasNoSecrets(t, cr)
	})

	t.Run("checkpoint rollback uses preimage", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, fieldManager)
		reconciler, executor, journal := newTestReconciler(t, clients)
		injected := errors.New("injected checkpoint failure")
		reconciler.Journal = &checkpointFailureJournal{journal: journal, err: injected}
		createChangeRequest(t, clients.dynamic, ns, "", nil)
		err := reconciler.Reconcile(t.Context(), ns, "cr-test")
		if err != nil {
			t.Fatal(err)
		}
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); !errors.Is(err, injected) {
			t.Fatalf("error=%v, want checkpoint failure", err)
		}
		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateRolledBack || cr.Status.Rollback.Result != "ok" || executor.rollbackCalls != 1 {
			t.Fatalf("state=%s rollback=%+v calls=%d", cr.Status.State, cr.Status.Rollback, executor.rollbackCalls)
		}
		if got := deploymentReplicas(t, clients.typed, ns); got != 1 {
			t.Fatalf("rollback did not use actual preimage: replicas=%d", got)
		}
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].After.Payload, 1)
		assertEvidenceHasNoSecrets(t, cr)
	})

	t.Run("ownership conflict stays unknown", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, "other-manager")
		reconciler, executor, _ := newTestReconciler(t, clients)
		createChangeRequest(t, clients.dynamic, ns, "", nil)
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err != nil {
			t.Fatal(err)
		}
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err == nil {
			t.Fatal("ownership conflict must remain visible")
		}
		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateUnknown || executor.rollbackCalls != 0 {
			t.Fatalf("state=%s rollbackCalls=%d", cr.Status.State, executor.rollbackCalls)
		}
		if got := deploymentReplicas(t, clients.typed, ns); got != 1 {
			t.Fatalf("conflict changed replicas: %d", got)
		}
		if len(cr.Status.OperationEvidence) != 1 {
			t.Fatalf("evidence=%+v", cr.Status.OperationEvidence)
		}
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].Before.Payload, 1)
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].Desired.Payload, 2)
	})

	t.Run("unknown recovers without execute", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, fieldManager)
		reconciler, executor, _ := newTestReconciler(t, clients)
		plan := planForTest(t, executor, ns)
		if err := executor.ExecutePlan(t.Context(), plan); err != nil {
			t.Fatal(err)
		}
		executor.executeCalls = 0
		createChangeRequest(t, clients.dynamic, ns, aegisv1.StateUnknown, evidenceForTest(plan))
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err != nil {
			t.Fatal(err)
		}
		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateCommitted || executor.executeCalls != 0 {
			t.Fatalf("state=%s executeCalls=%d", cr.Status.State, executor.executeCalls)
		}
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].After.Payload, 2)
	})

	t.Run("unchanged before rolls back without write", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, fieldManager)
		reconciler, executor, _ := newTestReconciler(t, clients)
		plan := planForTest(t, executor, ns)
		createChangeRequest(t, clients.dynamic, ns, aegisv1.StateUnknown, evidenceForTest(plan))
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err != nil {
			t.Fatal(err)
		}
		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateRolledBack || cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "not-required" {
			t.Fatalf("unexpected before recovery: state=%s rollback=%+v", cr.Status.State, cr.Status.Rollback)
		}
		if executor.executeCalls != 0 || executor.rollbackCalls != 0 {
			t.Fatalf("unexpected writes: execute=%d rollback=%d", executor.executeCalls, executor.rollbackCalls)
		}
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].After.Payload, 1)
	})

	t.Run("drift stays unknown", func(t *testing.T) {
		ns := createNamespace(t, clients.typed)
		createDeployment(t, clients.typed, ns, 1, true, fieldManager)
		reconciler, executor, _ := newTestReconciler(t, clients)
		plan := planForTest(t, executor, ns)
		deployment := getDeployment(t, clients.typed, ns)
		deployment.Labels = map[string]string{"drift": "true"}
		if _, err := clients.typed.AppsV1().Deployments(ns).Update(t.Context(), deployment, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		createChangeRequest(t, clients.dynamic, ns, aegisv1.StateUnknown, evidenceForTest(plan))
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err == nil {
			t.Fatal("drift must not be committed or rolled back")
		}
		cr := readChangeRequest(t, clients.dynamic, ns)
		if cr.Status.State != aegisv1.StateUnknown || executor.executeCalls != 0 || executor.rollbackCalls != 0 {
			t.Fatalf("state=%s execute=%d rollback=%d", cr.Status.State, executor.executeCalls, executor.rollbackCalls)
		}
		assertPayloadReplicas(t, cr.Status.OperationEvidence[0].After.Payload, 1)
	})
}

func startEnvtest(t *testing.T) envtestClients {
	t.Helper()
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Fatal("KUBEBUILDER_ASSETS is required")
	}
	env := &envtest.Environment{
		CRDDirectoryPaths:        []string{filepath.Join("..", "..", "..", "crds")},
		ErrorIfCRDPathMissing:    true,
		BinaryAssetsDirectory:    assets,
		ControlPlaneStartTimeout: 90 * time.Second,
		ControlPlaneStopTimeout:  60 * time.Second,
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})
	authn, certDir := newBackdatedAuthn(t)
	env.ControlPlane.GetAPIServer().CertDir = certDir
	env.ControlPlane.GetAPIServer().SecureServing.Authn = authn
	env.ControlPlane.GetAPIServer().SecureServing.CA = authn.caPEM
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	typed, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dynamicClient, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return envtestClients{typed: typed, dynamic: dynamicClient, config: cfg}
}

func newTestReconciler(t *testing.T, clients envtestClients) (*controller.Reconciler, *countingPlanExecutor, *harness.Journal) {
	t.Helper()
	journal, err := harness.Open(filepath.Join(t.TempDir(), "journal.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	executor := &countingPlanExecutor{ScaleExecutor: NewScaleExecutor(clients.typed)}
	reconciler := controller.NewReconciler(clients.dynamic)
	reconciler.Executor = executor
	reconciler.Journal = journal
	reconciler.Now = func() time.Time {
		return time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	}
	return reconciler, executor, journal
}

func createNamespace(t *testing.T, client kubernetes.Interface) string {
	t.Helper()
	name := strings.ToLower(strings.NewReplacer("/", "-", "_", "-").Replace(t.Name()))
	if _, err := client.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: name},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	return name
}

func createDeployment(t *testing.T, client kubernetes.Interface, ns string, replicas int32, apply bool, manager string) {
	t.Helper()
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "payments", Namespace: ns,
			Labels:      map[string]string{"app": "payments"},
			Annotations: map[string]string{"api-key": "do-not-store"},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "payments"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "payments"}},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{
					Name: "app", Image: "registry.k8s.io/pause:3.10",
					Env: []corev1.EnvVar{{Name: "PRIVATE_VALUE", Value: "do-not-store"}},
				}}},
			},
		},
	}
	if apply {
		deployment.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
		if manager == "" {
			manager = fieldManager
		}
		payload, err := json.Marshal(deployment)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.AppsV1().Deployments(ns).Patch(t.Context(), "payments", types.ApplyPatchType, payload, metav1.PatchOptions{FieldManager: manager}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := client.AppsV1().Deployments(ns).Create(t.Context(), deployment, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func createChangeRequest(t *testing.T, client dynamic.Interface, ns string, state aegisv1.ChangeRequestState, evidence []aegisv1.OperationEvidence) {
	t.Helper()
	cr := &aegisv1.ChangeRequest{
		TypeMeta: metav1.TypeMeta{APIVersion: "aegis.dev/v1alpha1", Kind: "ChangeRequest"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "cr-test", Namespace: ns,
		},
		Spec: aegisv1.ChangeRequestSpec{
			SessionRef: "session", IdempotencyKey: "idempotency-" + ns,
			Intent: "scale payments", Source: "human",
			Operations: []aegisv1.ChangeOperation{{
				Tool: "scale_deployment", RiskLevel: aegisv1.RiskR1,
				Args: map[string]any{"namespace": ns, "name": "payments", "replicas": int64(2), "from_replicas": int64(99)},
			}},
		},
	}
	if state != "" {
		cr.Status.State = state
	}
	if evidence != nil {
		cr.Status.OperationEvidence = evidence
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(cr)
	if err != nil {
		t.Fatal(err)
	}
	created, err := client.Resource(controller.DefaultGVR).Namespace(ns).Create(
		t.Context(), &unstructured.Unstructured{Object: obj}, metav1.CreateOptions{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if state != "" || evidence != nil {
		created.Object["status"] = obj["status"]
		if _, err := client.Resource(controller.DefaultGVR).Namespace(ns).UpdateStatus(
			t.Context(), created, metav1.UpdateOptions{},
		); err != nil {
			t.Fatal(err)
		}
	}
}

func planForTest(t *testing.T, executor *countingPlanExecutor, ns string) rollback.ExecutionPlan {
	t.Helper()
	plan, err := executor.Plan(t.Context(), rollback.Operation{Tool: "scale_deployment", Args: map[string]any{
		"namespace": ns, "name": "payments", "replicas": int64(2), "from_replicas": int64(99),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func evidenceForTest(plan rollback.ExecutionPlan) []aegisv1.OperationEvidence {
	return []aegisv1.OperationEvidence{{
		Operation: 1, Before: &plan.Before, Desired: &plan.Desired, After: plan.After,
	}}
}

func reconcileTimes(t *testing.T, reconciler *controller.Reconciler, ns string, count int) {
	t.Helper()
	for range count {
		if err := reconciler.Reconcile(t.Context(), ns, "cr-test"); err != nil {
			t.Fatal(err)
		}
	}
}

func readChangeRequest(t *testing.T, client dynamic.Interface, ns string) *aegisv1.ChangeRequest {
	t.Helper()
	obj, err := client.Resource(controller.DefaultGVR).Namespace(ns).Get(t.Context(), "cr-test", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cr := &aegisv1.ChangeRequest{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, cr); err != nil {
		t.Fatal(err)
	}
	return cr
}

func getDeployment(t *testing.T, client kubernetes.Interface, ns string) *appsv1.Deployment {
	t.Helper()
	deployment, err := client.AppsV1().Deployments(ns).Get(t.Context(), "payments", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return deployment
}

func deploymentReplicas(t *testing.T, client kubernetes.Interface, ns string) int32 {
	t.Helper()
	deployment := getDeployment(t, client, ns)
	if deployment.Spec.Replicas == nil {
		t.Fatal("deployment replicas missing")
	}
	return *deployment.Spec.Replicas
}

func assertPayloadReplicas(t *testing.T, payload map[string]any, want int64) {
	t.Helper()
	got, err := replicasFromPayload(payload)
	if err != nil || got != want {
		t.Fatalf("replicas=%d err=%v, want %d", got, err, want)
	}
}

func hasApplyManager(deployment *appsv1.Deployment, manager string) bool {
	for _, entry := range deployment.ManagedFields {
		if entry.Manager == manager && entry.Operation == "Apply" {
			return true
		}
	}
	return false
}

func assertEvidenceHasNoSecrets(t *testing.T, cr *aegisv1.ChangeRequest) {
	t.Helper()
	raw, err := json.Marshal(cr.Status.OperationEvidence)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"do-not-store", "PRIVATE_VALUE", "api-key"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("evidence contains %q: %s", secret, raw)
		}
	}
}
