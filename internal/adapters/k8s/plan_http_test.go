package k8s

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/aegis-dev/aegis/internal/rollback"
)

type recordedPatch struct {
	dryRun       bool
	force        string
	fieldManager string
	contentType  string
	complete     bool
}

type fakeKube struct {
	mu      sync.Mutex
	current *appsv1.Deployment
	path    string
	patches []recordedPatch
}

func TestScalePlanHTTP(t *testing.T) {
	executor, api := newFakeKube(t, validDeployment())
	plan, err := executor.Plan(t.Context(), scaleOperation())
	if err != nil {
		t.Fatal(err)
	}
	if err := executor.ExecutePlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	after, err := executor.VerifyPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	plan.After = after
	if _, err := executor.RollbackPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if got := api.replicas(); got != 1 {
		t.Fatalf("rollback replicas=%d, want 1", got)
	}
	if len(api.patches) != 4 {
		t.Fatalf("patches=%d, want two dry-runs and two applies", len(api.patches))
	}
	dryRuns := 0
	for _, patch := range api.patches {
		if patch.dryRun {
			dryRuns++
		}
		if patch.force != "false" || patch.fieldManager != fieldManager || patch.contentType != string(types.ApplyPatchType) || !patch.complete {
			t.Fatalf("invalid patch contract: %+v", patch)
		}
	}
	if dryRuns != 2 {
		t.Fatalf("dryRuns=%d, want 2", dryRuns)
	}
}

func TestScalePlanFailuresHTTP(t *testing.T) {
	tests := []struct {
		name         string
		wantConflict bool
		prepare      func(*fakeKube, *rollback.ExecutionPlan)
		call         func(*ScaleExecutor, rollback.ExecutionPlan) error
	}{
		{
			name: "preimage changed", wantConflict: true,
			prepare: func(api *fakeKube, _ *rollback.ExecutionPlan) {
				api.current.ResourceVersion = "2"
			},
			call: func(e *ScaleExecutor, plan rollback.ExecutionPlan) error {
				return e.ExecutePlan(t.Context(), plan)
			},
		},
		{
			name: "desired hash changed", wantConflict: true,
			prepare: func(_ *fakeKube, plan *rollback.ExecutionPlan) {
				plan.Desired.ObjectHash = "sha256:tampered"
			},
			call: func(e *ScaleExecutor, plan rollback.ExecutionPlan) error {
				return e.ExecutePlan(t.Context(), plan)
			},
		},
		{
			name: "owner conflict", wantConflict: true,
			prepare: func(api *fakeKube, _ *rollback.ExecutionPlan) {
				api.current.ManagedFields[0].Manager = "other"
			},
			call: func(e *ScaleExecutor, plan rollback.ExecutionPlan) error {
				_, err := e.VerifyPlan(t.Context(), plan)
				return err
			},
		},
		{
			name: "missing after for rollback",
			prepare: func(_ *fakeKube, plan *rollback.ExecutionPlan) {
				plan.After = nil
			},
			call: func(e *ScaleExecutor, plan rollback.ExecutionPlan) error {
				_, err := e.RollbackPlan(t.Context(), plan)
				return err
			},
		},
		{
			name: "invalid desired contract",
			prepare: func(_ *fakeKube, plan *rollback.ExecutionPlan) {
				plan.Desired.PatchType = "SSA"
			},
			call: func(e *ScaleExecutor, plan rollback.ExecutionPlan) error {
				return e.ExecutePlan(t.Context(), plan)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, api := newFakeKube(t, validDeployment())
			plan, err := executor.Plan(t.Context(), scaleOperation())
			if err != nil {
				t.Fatal(err)
			}
			tt.prepare(api, &plan)
			err = tt.call(executor, plan)
			if err == nil {
				t.Fatal("expected failure")
			}
			if tt.wantConflict && !apierrors.IsConflict(err) {
				t.Fatalf("error=%v, want conflict", err)
			}
			if len(api.patches) != 0 {
				t.Fatalf("unexpected patches: %+v", api.patches)
			}
		})
	}
}

func TestScalePlanVerifyRejectsTamperingAndDrift(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*fakeKube, *rollback.ExecutionPlan)
	}{
		{
			name: "desired hash tampered",
			mutate: func(_ *fakeKube, plan *rollback.ExecutionPlan) {
				plan.Desired.ObjectHash = "sha256:tampered"
			},
		},
		{
			name: "unrelated field drift",
			mutate: func(api *fakeKube, _ *rollback.ExecutionPlan) {
				api.current.Labels = map[string]string{"drift": "true"}
			},
		},
		{
			name: "additional apply owner",
			mutate: func(api *fakeKube, _ *rollback.ExecutionPlan) {
				api.current.ManagedFields = append(api.current.ManagedFields, metav1.ManagedFieldsEntry{
					Operation: "Apply", Manager: "other",
					FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`),
				})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			executor, api := newFakeKube(t, validDeployment())
			plan, err := executor.Plan(t.Context(), scaleOperation())
			if err != nil {
				t.Fatal(err)
			}
			if err := executor.ExecutePlan(t.Context(), plan); err != nil {
				t.Fatal(err)
			}
			tt.mutate(api, &plan)
			after, err := executor.VerifyPlan(t.Context(), plan)
			if !apierrors.IsConflict(err) {
				t.Fatalf("error=%v, want conflict", err)
			}
			if after == nil {
				t.Fatal("conflict must retain the actual after snapshot")
			}
		})
	}
}

func TestScalePlanRollbackRejectsTamperedDesired(t *testing.T) {
	executor, api := newFakeKube(t, validDeployment())
	plan, err := executor.Plan(t.Context(), scaleOperation())
	if err != nil {
		t.Fatal(err)
	}
	if err := executor.ExecutePlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	plan.After, err = executor.VerifyPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	patchesBeforeRollback := len(api.patches)
	plan.Desired.ObjectHash = "sha256:tampered"
	if _, err := executor.RollbackPlan(t.Context(), plan); !apierrors.IsConflict(err) {
		t.Fatalf("error=%v, want conflict", err)
	}
	if len(api.patches) != patchesBeforeRollback {
		t.Fatalf("tampered evidence caused rollback patches: %+v", api.patches[patchesBeforeRollback:])
	}
	if got := api.replicas(); got != 2 {
		t.Fatalf("tampered evidence changed replicas to %d", got)
	}
}

func newFakeKube(t *testing.T, deployment *appsv1.Deployment) (*ScaleExecutor, *fakeKube) {
	t.Helper()
	api := &fakeKube{
		current: deployment.DeepCopy(),
		path:    "/apis/apps/v1/namespaces/" + deployment.Namespace + "/deployments/" + deployment.Name,
	}
	server := httptest.NewServer(http.HandlerFunc(api.serveHTTP))
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return NewScaleExecutor(client), api
}

func (f *fakeKube) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != f.path {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodGet {
		f.writeJSON(w)
		return
	}
	if r.Method != http.MethodPatch {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	spec, ok := body["spec"].(map[string]any)
	if !ok {
		http.Error(w, "missing spec", http.StatusBadRequest)
		return
	}
	replicas, err := replicaInt(spec["replicas"])
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, hasSelector := spec["selector"]
	_, hasTemplate := spec["template"]
	dryRun := r.URL.Query().Get("dryRun") == "All"
	f.patches = append(f.patches, recordedPatch{
		dryRun: dryRun, force: r.URL.Query().Get("force"), fieldManager: r.URL.Query().Get("fieldManager"),
		contentType: r.Header.Get("Content-Type"), complete: hasSelector && hasTemplate,
	})
	if dryRun {
		f.writeJSON(w)
		return
	}
	replicas32 := int32(replicas) //nolint:gosec // replicaInt 已限制在 int32 范围内
	f.current.Spec.Replicas = &replicas32
	f.current.ResourceVersion = strconv.Itoa(len(f.patches) + 1)
	f.current.ManagedFields = []metav1.ManagedFieldsEntry{{
		Operation: "Apply", Manager: fieldManager,
		FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`),
	}}
	f.writeJSON(w)
}

func (f *fakeKube) writeJSON(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(f.current); err != nil {
		http.Error(w, "encode response", http.StatusInternalServerError)
	}
}

func (f *fakeKube) replicas() int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.current.Spec.Replicas == nil {
		return 0
	}
	return *f.current.Spec.Replicas
}

func validDeployment() *appsv1.Deployment {
	return &appsv1.Deployment{
		TypeMeta: metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "payments", Namespace: "shop", UID: types.UID("uid-1"), ResourceVersion: "1",
			ManagedFields: []metav1.ManagedFieldsEntry{{
				Operation: "Apply", Manager: fieldManager,
				FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`),
			}},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(1),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "payments"}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "payments"}},
				Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "pause"}}},
			},
		},
	}
}

func scaleOperation() rollback.Operation {
	return rollback.Operation{Tool: "scale_deployment", Args: map[string]any{
		"namespace": "shop", "name": "payments", "replicas": int64(2), "from_replicas": int64(99),
	}}
}
