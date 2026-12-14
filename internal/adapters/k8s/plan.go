package k8s

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/rollback"
)

const fieldManager = "aegis"

// Plan 读取执行前对象，并生成只允许 replicas 的 SSA 执行计划。
func (e *ScaleExecutor) Plan(ctx context.Context, op rollback.Operation) (rollback.ExecutionPlan, error) {
	ns, name, replicas, err := scaleArgs(op)
	if err != nil {
		return rollback.ExecutionPlan{}, err
	}
	deployment, err := e.cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return rollback.ExecutionPlan{}, fmt.Errorf("plan scale %s/%s: %w", ns, name, err)
	}
	before, err := snapshotDeployment(deployment)
	if err != nil {
		return rollback.ExecutionPlan{}, err
	}
	manifest, err := applyManifest(deployment, ns, name, replicas)
	if err != nil {
		return rollback.ExecutionPlan{}, err
	}
	desiredHash, err := hashJSON(manifest)
	if err != nil {
		return rollback.ExecutionPlan{}, err
	}
	return rollback.ExecutionPlan{
		Operation: op,
		Before:    before,
		Desired: aegisv1.DesiredState{
			PatchType: string(types.ApplyPatchType), FieldManager: fieldManager,
			ObjectHash: desiredHash, Payload: scalePayload(replicas),
		},
	}, nil
}

// ExecutePlan 先 dry-run，再核对 preimage，最后以 aegis 身份执行 SSA。
func (e *ScaleExecutor) ExecutePlan(ctx context.Context, plan rollback.ExecutionPlan) error {
	ns, name, replicas, err := planParts(plan)
	if err != nil {
		return err
	}
	return e.applyScale(ctx, scaleApplyRequest{
		namespace: ns, name: name, replicas: replicas, desiredHash: plan.Desired.ObjectHash,
		guard: func(current *appsv1.Deployment) error {
			snapshot, err := snapshotDeployment(current)
			if err != nil {
				return err
			}
			if !plan.Before.Matches(&snapshot) {
				return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("preimage changed"))
			}
			return nil
		},
	})
}

// VerifyPlan 核对实际对象、完整期望哈希、replicas 所有权与期望副本数，并返回 after 快照。
func (e *ScaleExecutor) VerifyPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	ns, name, replicas, err := planParts(plan)
	if err != nil {
		return nil, err
	}
	deployment, err := e.cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("verify scale %s/%s: %w", ns, name, err)
	}
	after, err := snapshotDeployment(deployment)
	if err != nil {
		return nil, err
	}
	if after.UID != plan.Before.UID {
		return &after, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("deployment uid changed"))
	}
	if err := checkDesiredManifest(deployment, ns, name, replicas, plan.Desired.ObjectHash); err != nil {
		return &after, err
	}
	if owner := appliedReplicaManager(deployment); owner != "" && owner != fieldManager {
		return &after, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("replicas owned by %s", owner))
	}
	if actual := *deployment.Spec.Replicas; actual != replicas {
		return &after, fmt.Errorf("verify %s/%s: replicas=%d want=%d", ns, name, actual, replicas)
	}
	return &after, nil
}

// RollbackPlan 以真实 before 回写 replicas，并返回回滚后的 after。
func (e *ScaleExecutor) RollbackPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	ns, name, desiredReplicas, err := planParts(plan)
	if err != nil {
		return nil, err
	}
	beforeReplicas, err := replicasFromPayload(plan.Before.Payload)
	if err != nil {
		return nil, err
	}
	if plan.After == nil {
		return nil, fmt.Errorf("rollback requires a verified after snapshot")
	}
	if err := e.applyScale(ctx, scaleApplyRequest{
		namespace: ns, name: name, replicas: int32(beforeReplicas), //nolint:gosec // replicaInt 已限制在 int32 范围内
		guard: func(current *appsv1.Deployment) error {
			snapshot, err := snapshotDeployment(current)
			if err != nil {
				return err
			}
			if !plan.After.Matches(&snapshot) {
				return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("after state changed"))
			}
			if *current.Spec.Replicas != desiredReplicas {
				return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("rollback requires the desired state"))
			}
			return checkDesiredManifest(current, ns, name, desiredReplicas, plan.Desired.ObjectHash)
		},
	}); err != nil {
		return nil, err
	}
	deployment, err := e.cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("verify rollback %s/%s: %w", ns, name, err)
	}
	after, err := snapshotDeployment(deployment)
	if err != nil {
		return nil, err
	}
	if after.UID != plan.Before.UID {
		return &after, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("deployment uid changed during rollback"))
	}
	if err := checkDesiredManifest(deployment, ns, name, desiredReplicas, plan.Desired.ObjectHash); err != nil {
		return &after, err
	}
	if owner := appliedReplicaManager(deployment); owner != "" && owner != fieldManager {
		return &after, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("replicas owned by %s after rollback", owner))
	}
	actual, err := replicasFromPayload(after.Payload)
	if err != nil {
		return &after, fmt.Errorf("decode rollback replicas: %w", err)
	}
	if actual != beforeReplicas {
		return &after, fmt.Errorf("rollback replicas=%d want=%d", actual, beforeReplicas)
	}
	return &after, nil
}

type scaleApplyRequest struct {
	namespace   string
	name        string
	replicas    int32
	desiredHash string
	guard       func(*appsv1.Deployment) error
}

func (e *ScaleExecutor) applyScale(ctx context.Context, request scaleApplyRequest) error {
	if request.guard == nil {
		return fmt.Errorf("apply guard required")
	}
	current, err := e.cs.AppsV1().Deployments(request.namespace).Get(ctx, request.name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read before scale %s/%s: %w", request.namespace, request.name, err)
	}
	if err := request.guard(current); err != nil {
		return err
	}
	manifest, err := applyManifest(current, request.namespace, request.name, request.replicas)
	if err != nil {
		return err
	}
	desiredHash, err := hashJSON(manifest)
	if err != nil {
		return err
	}
	if request.desiredHash != "" && request.desiredHash != desiredHash {
		return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, request.name, fmt.Errorf("desired manifest changed"))
	}
	patch, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode scale patch: %w", err)
	}
	force := false
	options := metav1.PatchOptions{FieldManager: fieldManager, Force: &force, DryRun: []string{metav1.DryRunAll}}
	if _, err := e.cs.AppsV1().Deployments(request.namespace).Patch(ctx, request.name, types.ApplyPatchType, patch, options); err != nil {
		return fmt.Errorf("dry-run scale %s/%s: %w", request.namespace, request.name, err)
	}
	latest, err := e.cs.AppsV1().Deployments(request.namespace).Get(ctx, request.name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read before apply %s/%s: %w", request.namespace, request.name, err)
	}
	if err := request.guard(latest); err != nil {
		return err
	}
	options.DryRun = nil
	if _, err := e.cs.AppsV1().Deployments(request.namespace).Patch(ctx, request.name, types.ApplyPatchType, patch, options); err != nil {
		return fmt.Errorf("scale %s/%s: %w", request.namespace, request.name, err)
	}
	return nil
}

func planParts(plan rollback.ExecutionPlan) (string, string, int32, error) {
	ns, name, replicas, err := scaleArgs(plan.Operation)
	if err != nil {
		return "", "", 0, err
	}
	if plan.Before.UID == "" || plan.Before.ResourceVersion == "" || plan.Before.ObjectHash == "" {
		return "", "", 0, fmt.Errorf("incomplete preimage")
	}
	if _, err := replicasFromPayload(plan.Before.Payload); err != nil {
		return "", "", 0, err
	}
	if plan.Desired.PatchType != string(types.ApplyPatchType) || plan.Desired.FieldManager != fieldManager {
		return "", "", 0, fmt.Errorf("invalid desired patch contract")
	}
	desiredReplicas, err := replicasFromPayload(plan.Desired.Payload)
	if err != nil || desiredReplicas != int64(replicas) || !jsonEqual(plan.Desired.Payload, scalePayload(replicas)) {
		return "", "", 0, fmt.Errorf("desired replicas do not match operation")
	}
	if plan.Desired.ObjectHash == "" {
		return "", "", 0, fmt.Errorf("desired manifest hash is empty")
	}
	return ns, name, replicas, nil
}

func snapshotDeployment(deployment *appsv1.Deployment) (aegisv1.ResourceSnapshot, error) {
	if deployment == nil || deployment.UID == "" || deployment.ResourceVersion == "" || deployment.Spec.Replicas == nil {
		return aegisv1.ResourceSnapshot{}, fmt.Errorf("deployment identity or replicas missing")
	}
	objectHash, err := hashJSON(struct {
		TypeMeta   metav1.TypeMeta       `json:",inline"`
		ObjectMeta metav1.ObjectMeta     `json:"metadata"`
		Spec       appsv1.DeploymentSpec `json:"spec"`
	}{TypeMeta: deployment.TypeMeta, ObjectMeta: deployment.ObjectMeta, Spec: deployment.Spec})
	if err != nil {
		return aegisv1.ResourceSnapshot{}, err
	}
	return aegisv1.ResourceSnapshot{
		UID: string(deployment.UID), ResourceVersion: deployment.ResourceVersion,
		ObjectHash: objectHash, Payload: scalePayload(*deployment.Spec.Replicas),
	}, nil
}

func scalePayload(replicas int32) map[string]any {
	return map[string]any{"spec": map[string]any{"replicas": replicas}}
}

func applyManifest(deployment *appsv1.Deployment, ns, name string, replicas int32) (map[string]any, error) {
	if deployment == nil {
		return nil, fmt.Errorf("cannot build desired manifest from nil deployment")
	}
	desired := deployment.DeepCopy()
	desired.TypeMeta = metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"}
	desired.Namespace = ns
	desired.Name = name
	desired.ResourceVersion = ""
	desired.Generation = 0
	desired.ManagedFields = nil
	desired.Status = appsv1.DeploymentStatus{}
	desired.Spec.Replicas = &replicas
	encoded, err := json.Marshal(desired)
	if err != nil {
		return nil, fmt.Errorf("encode desired deployment: %w", err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(encoded, &manifest); err != nil {
		return nil, fmt.Errorf("decode desired deployment: %w", err)
	}
	delete(manifest, "status")
	return manifest, nil
}

func checkDesiredManifest(deployment *appsv1.Deployment, ns, name string, replicas int32, expectedHash string) error {
	manifest, err := applyManifest(deployment, ns, name, replicas)
	if err != nil {
		return err
	}
	actualHash, err := hashJSON(manifest)
	if err != nil {
		return err
	}
	if actualHash != expectedHash {
		return apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, fmt.Errorf("desired manifest does not match evidence"))
	}
	return nil
}

func replicasFromPayload(payload map[string]any) (int64, error) {
	if len(payload) != 1 {
		return 0, fmt.Errorf("snapshot payload must contain only spec")
	}
	spec, ok := payload["spec"].(map[string]any)
	if !ok || len(spec) != 1 {
		return 0, fmt.Errorf("snapshot spec must contain only replicas")
	}
	raw, ok := spec["replicas"]
	if !ok {
		return 0, fmt.Errorf("snapshot replicas missing")
	}
	return replicaInt(raw)
}

func replicaInt(value any) (int64, error) {
	switch n := value.(type) {
	case int:
		return replicaInt(int64(n))
	case int32:
		if n < 0 {
			return 0, fmt.Errorf("replicas out of range")
		}
		return int64(n), nil
	case int64:
		if n < 0 || n > math.MaxInt32 {
			return 0, fmt.Errorf("replicas out of range")
		}
		return n, nil
	case uint:
		return replicaInt(uint64(n))
	case uint32:
		return int64(n), nil
	case uint64:
		if n > math.MaxInt32 {
			return 0, fmt.Errorf("replicas out of range")
		}
		return int64(n), nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 || n > math.MaxInt32 {
			return 0, fmt.Errorf("replicas must be a bounded integer")
		}
		return int64(n), nil
	case json.Number:
		value, err := strconv.ParseFloat(n.String(), 64)
		if err != nil {
			return 0, fmt.Errorf("invalid replicas: %w", err)
		}
		return replicaInt(value)
	default:
		return 0, fmt.Errorf("replicas must be numeric")
	}
}

func appliedReplicaManager(deployment *appsv1.Deployment) string {
	owner := ""
	for _, entry := range deployment.ManagedFields {
		if entry.Operation != "Apply" {
			continue
		}
		var fields map[string]any
		if entry.FieldsV1 == nil || len(entry.FieldsV1.GetRawBytes()) == 0 || json.Unmarshal(entry.FieldsV1.GetRawBytes(), &fields) != nil {
			return "<invalid>"
		}
		spec, ok := fields["f:spec"].(map[string]any)
		if !ok {
			return "<invalid>"
		}
		if _, ok := spec["f:replicas"]; !ok {
			continue
		}
		if entry.Manager == "" {
			return "<invalid>"
		}
		if entry.Manager != fieldManager {
			return entry.Manager
		}
		owner = entry.Manager
	}
	return owner
}

func hashJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode object hash: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func jsonEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}
