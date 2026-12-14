package k8s

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/aegis-dev/aegis/internal/rollback"
)

func TestPlanCapturesLimitedPreimage(t *testing.T) {
	secret := "do-not-store"
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name: "payments", Namespace: "shop", UID: types.UID("uid-1"), ResourceVersion: "1",
			Annotations: map[string]string{"api-key": secret},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: int32Ptr(1),
			Template: podTemplateWithSecret(secret),
		},
	}
	executor := NewScaleExecutor(fake.NewSimpleClientset(deployment))
	plan, err := executor.Plan(t.Context(), rollback.Operation{Tool: "scale_deployment", Args: map[string]any{
		"namespace": "shop", "name": "payments", "replicas": int64(2), "from_replicas": int64(99),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Before.UID != "uid-1" || plan.Before.ResourceVersion != "1" || plan.Before.ObjectHash == "" {
		t.Fatalf("invalid preimage: %+v", plan.Before)
	}
	if plan.Desired.FieldManager != fieldManager || plan.Desired.PatchType != string(types.ApplyPatchType) || plan.Desired.ObjectHash == "" {
		t.Fatalf("invalid desired state: %+v", plan.Desired)
	}
	beforeReplicas, err := replicasFromPayload(plan.Before.Payload)
	if err != nil || beforeReplicas != 1 {
		t.Fatalf("before replicas=%d err=%v", beforeReplicas, err)
	}
	desiredReplicas, err := replicasFromPayload(plan.Desired.Payload)
	if err != nil || desiredReplicas != 2 {
		t.Fatalf("desired replicas=%d err=%v", desiredReplicas, err)
	}
	raw, err := json.Marshal([]any{plan.Before, plan.Desired})
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{secret, "PRIVATE_VALUE", "api-key"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("evidence contains %q: %s", forbidden, raw)
		}
	}
}

func TestReplicaIntBounds(t *testing.T) {
	tests := []struct {
		name    string
		value   any
		want    int64
		wantErr bool
	}{
		{name: "integer", value: int64(2), want: 2},
		{name: "json integer", value: json.Number("2"), want: 2},
		{name: "integral float", value: float64(2), want: 2},
		{name: "fraction", value: 2.5, wantErr: true},
		{name: "negative", value: int32(-1), wantErr: true},
		{name: "nan", value: math.NaN(), wantErr: true},
		{name: "infinity", value: math.Inf(1), wantErr: true},
		{name: "overflow", value: int64(math.MaxInt32) + 1, wantErr: true},
		{name: "string", value: "two", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := replicaInt(tt.value)
			if tt.wantErr && err == nil {
				t.Fatalf("value %v should fail", tt.value)
			}
			if !tt.wantErr && (err != nil || got != tt.want) {
				t.Fatalf("got=%d err=%v, want %d", got, err, tt.want)
			}
		})
	}
}

func TestReplicasFromPayloadRejectsExtraFields(t *testing.T) {
	for _, payload := range []map[string]any{
		nil,
		{"spec": map[string]any{}},
		{"spec": map[string]any{"replicas": 1, "image": "secret"}},
		{"spec": map[string]any{"replicas": 1}, "metadata": map[string]any{"secret": true}},
	} {
		if _, err := replicasFromPayload(payload); err == nil {
			t.Fatalf("payload should be rejected: %+v", payload)
		}
	}
}

func TestAppliedReplicaManager(t *testing.T) {
	deployment := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{ManagedFields: []metav1.ManagedFieldsEntry{
		{Operation: "Apply", Manager: "other"},
		{Operation: "Apply", Manager: "other", FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`)},
	}}}
	if got := appliedReplicaManager(deployment); got != "<invalid>" {
		t.Fatalf("nil fields should fail closed, got %q", got)
	}
	deployment.ManagedFields[0].FieldsV1 = metav1.NewFieldsV1(`{"f:spec":{"f:replicas":{}}}`)
	if got := appliedReplicaManager(deployment); got != "other" {
		t.Fatalf("owner=%q, want other", got)
	}
	deployment.ManagedFields[0].Operation = "Update"
	deployment.ManagedFields[1].Operation = "Update"
	if got := appliedReplicaManager(deployment); got != "" {
		t.Fatalf("update ownership should not block SSA, got %q", got)
	}
}

func podTemplateWithSecret(secret string) (template corev1.PodTemplateSpec) {
	template.Spec.Containers = []corev1.Container{{
		Name: "app", Image: "pause", Env: []corev1.EnvVar{{Name: "PRIVATE_VALUE", Value: secret}},
	}}
	return template
}
