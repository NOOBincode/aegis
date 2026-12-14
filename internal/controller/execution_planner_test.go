package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/harness"
	"github.com/aegis-dev/aegis/internal/rollback"
)

type fakePlanner struct {
	before        any
	actual        any
	calls         []string
	executeCalls  int
	rollbackCalls int
	planErr       error
	executeErr    error
	verifyErr     error
	rollbackErr   error
}

func newFakePlanner() *fakePlanner {
	return &fakePlanner{before: int64(1), actual: int64(1)}
}

func (f *fakePlanner) Plan(_ context.Context, op rollback.Operation) (rollback.ExecutionPlan, error) {
	if f.planErr != nil {
		return rollback.ExecutionPlan{}, f.planErr
	}
	return rollback.ExecutionPlan{
		Operation: op,
		Before:    f.snapshot(f.before),
		Desired: aegisv1.DesiredState{
			PatchType: string(types.ApplyPatchType), FieldManager: "aegis",
			ObjectHash: "sha256:desired", Payload: map[string]any{"spec": map[string]any{"replicas": op.Args["replicas"]}},
		},
	}, nil
}

func (f *fakePlanner) ExecutePlan(_ context.Context, plan rollback.ExecutionPlan) error {
	f.calls = append(f.calls, "execute")
	f.executeCalls++
	if f.executeErr != nil {
		return f.executeErr
	}
	f.actual = plan.Operation.Args["replicas"]
	return nil
}

func (f *fakePlanner) VerifyPlan(_ context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	f.calls = append(f.calls, "verify")
	after := f.snapshot(f.actual)
	if f.verifyErr != nil {
		return &after, f.verifyErr
	}
	if f.actual != plan.Operation.Args["replicas"] {
		return &after, errors.New("actual state differs from desired")
	}
	return &after, nil
}

func (f *fakePlanner) RollbackPlan(_ context.Context, _ rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	f.calls = append(f.calls, "rollback")
	f.rollbackCalls++
	if f.rollbackErr != nil {
		after := f.snapshot(f.actual)
		return &after, f.rollbackErr
	}
	f.actual = f.before
	after := f.snapshot(f.actual)
	return &after, nil
}

func (f *fakePlanner) Execute(context.Context, rollback.Operation) error {
	return errors.New("unexpected legacy execute")
}

func (f *fakePlanner) Verify(context.Context, rollback.Operation) error {
	return errors.New("unexpected legacy verify")
}

func (f *fakePlanner) Rollback(context.Context, rollback.Operation) error {
	return errors.New("unexpected legacy rollback")
}

func (f *fakePlanner) snapshot(replicas any) aegisv1.ResourceSnapshot {
	return aegisv1.ResourceSnapshot{
		UID: "uid-cr-test", ResourceVersion: "1", ObjectHash: fmt.Sprintf("sha256:%v", replicas),
		Payload: map[string]any{"spec": map[string]any{"replicas": replicas}},
	}
}

func TestPlannedExecutionEvidence(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	planner := newFakePlanner()
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
		t.Fatal(err)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateCommitted || len(cr.Status.OperationEvidence) != 1 {
		t.Fatalf("state=%s evidence=%+v", cr.Status.State, cr.Status.OperationEvidence)
	}
	evidence := cr.Status.OperationEvidence[0]
	assertReplicaValue(t, evidence.Before.Payload, int64(1))
	assertReplicaValue(t, evidence.Desired.Payload, int64(2))
	assertReplicaValue(t, evidence.After.Payload, int64(2))
	if evidence.Before.UID != evidence.After.UID || evidence.Before.ObjectHash == evidence.After.ObjectHash {
		t.Fatalf("unexpected snapshot identity: before=%+v after=%+v", evidence.Before, evidence.After)
	}
}

func TestPlannedCheckpointRollbackUsesPreimage(t *testing.T) {
	obj := newFakeCR("Pending", false)
	spec, ok := obj.Object["spec"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture spec")
	}
	operations, ok := spec["operations"].([]any)
	if !ok || len(operations) != 1 {
		t.Fatal("invalid fixture operations")
	}
	operation, ok := operations[0].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture operation")
	}
	args, ok := operation["args"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture operation args")
	}
	args["from_replicas"] = int64(99)
	fixture := newJournalFixture(t, obj)
	planner := newFakePlanner()
	fixture.reconciler.Executor = planner
	injected := errors.New("injected checkpoint failure")
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail:    func(event harness.Event) bool { return event.Type == harness.EventCheckpoint },
		err:     injected,
	}
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); !errors.Is(err, injected) {
		t.Fatalf("error=%v, want checkpoint failure", err)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateRolledBack || planner.rollbackCalls != 1 {
		t.Fatalf("state=%s rollbackCalls=%d", cr.Status.State, planner.rollbackCalls)
	}
	assertReplicaValue(t, cr.Status.OperationEvidence[0].After.Payload, int64(1))
}

func TestPlannedUnknownBeforeRollsBackWithoutExecute(t *testing.T) {
	obj := newFakeCR("Unknown", false)
	planner := newFakePlanner()
	plan, err := planner.Plan(t.Context(), plannerOperation())
	if err != nil {
		t.Fatal(err)
	}
	setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 1, Before: &plan.Before, Desired: &plan.Desired}})
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
		t.Fatal(err)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateRolledBack || cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "not-required" {
		t.Fatalf("unexpected before recovery: state=%s rollback=%+v", cr.Status.State, cr.Status.Rollback)
	}
	if planner.executeCalls != 0 || planner.rollbackCalls != 0 {
		t.Fatalf("unexpected writes: execute=%d rollback=%d", planner.executeCalls, planner.rollbackCalls)
	}
	assertReplicaValue(t, cr.Status.OperationEvidence[0].After.Payload, int64(1))
}

func TestPlannedUnknownDriftStaysUnknown(t *testing.T) {
	obj := newFakeCR("Unknown", false)
	planner := newFakePlanner()
	plan, err := planner.Plan(t.Context(), plannerOperation())
	if err != nil {
		t.Fatal(err)
	}
	setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 1, Before: &plan.Before, Desired: &plan.Desired}})
	planner.actual = int64(3)
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("drift must not be committed or rolled back")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateUnknown || planner.executeCalls != 0 || planner.rollbackCalls != 0 {
		t.Fatalf("state=%s execute=%d rollback=%d", cr.Status.State, planner.executeCalls, planner.rollbackCalls)
	}
	assertReplicaValue(t, cr.Status.OperationEvidence[0].After.Payload, int64(3))
}

func TestPrepareExecutionRequiresPlannerForEvidence(t *testing.T) {
	obj := newFakeCR("Pending", false)
	planner := newFakePlanner()
	plan, err := planner.Plan(t.Context(), plannerOperation())
	if err != nil {
		t.Fatal(err)
	}
	setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 1, Before: &plan.Before, Desired: &plan.Desired}})
	status, ok := obj.Object["status"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture status")
	}
	status["state"] = "Pending"
	fixture := newJournalFixture(t, obj)
	executor := &fakeExec{}
	fixture.reconciler.Executor = executor
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("evidence must not fall back to legacy execution")
	}
	if executor.executed != 0 {
		t.Fatalf("legacy executor was called: %d", executor.executed)
	}
}

func TestRecoveryRejectsIncompleteEvidence(t *testing.T) {
	obj := newFakeCR("Unknown", false)
	setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 1}})
	fixture := newJournalFixture(t, obj)
	planner := newFakePlanner()
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("incomplete evidence must fail closed")
	}
	if got := stateForTest(t, fixture); got != string(StateUnknown) {
		t.Fatalf("state=%s, want Unknown", got)
	}
	if len(planner.calls) != 0 {
		t.Fatalf("unexpected calls: %v", planner.calls)
	}
}

func TestPlannedExecutionFailuresAreUnknown(t *testing.T) {
	tests := []struct {
		name       string
		executeErr error
		verifyErr  error
	}{
		{name: "execute timeout", executeErr: errors.New("execute timeout")},
		{name: "verify timeout", verifyErr: errors.New("verify timeout")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixture := newJournalFixture(t, newFakeCR("Pending", false))
			planner := newFakePlanner()
			planner.executeErr = tt.executeErr
			planner.verifyErr = tt.verifyErr
			fixture.reconciler.Executor = planner
			if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
				t.Fatal("failure must remain visible")
			}
			if got := stateForTest(t, fixture); got != string(StateUnknown) {
				t.Fatalf("state=%s, want Unknown", got)
			}
			if planner.rollbackCalls != 0 {
				t.Fatalf("generic failure caused rollback: %d", planner.rollbackCalls)
			}
		})
	}
}

func TestPlannedRollbackFailureIsPartial(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	planner := newFakePlanner()
	planner.rollbackErr = errors.New("inverse failed")
	fixture.reconciler.Executor = planner
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail:    func(event harness.Event) bool { return event.Type == harness.EventCheckpoint },
		err:     errors.New("checkpoint failed"),
	}
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("rollback failure must remain visible")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StatePartiallyRolledBack || cr.Status.Rollback.Result != "partial" {
		t.Fatalf("unexpected rollback status: %+v", cr.Status)
	}
}

func TestPlanFailureDoesNotExecute(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	planner := newFakePlanner()
	planner.planErr = errors.New("plan failed")
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("plan failure must be returned")
	}
	if len(planner.calls) != 0 {
		t.Fatalf("executor called after plan failure: %v", planner.calls)
	}
	if got := stateForTest(t, fixture); got != string(StatePending) {
		t.Fatalf("state=%s, want Pending", got)
	}
}

func TestBeforeConfirmedRejectsConflict(t *testing.T) {
	snapshot := aegisv1.ResourceSnapshot{UID: "uid", ResourceVersion: "1", ObjectHash: "hash", Payload: map[string]any{}}
	step := executionStep{before: &snapshot}
	if beforeConfirmed(step, &snapshot, apierrors.NewConflict(schema.GroupResource{Group: "apps", Resource: "deployments"}, "payments", errors.New("conflict"))) {
		t.Fatal("conflict must not become rollback confirmation")
	}
	if !beforeConfirmed(step, &snapshot, errors.New("mismatch")) {
		t.Fatal("unchanged before should be confirmed")
	}
	if beforeConfirmed(step, &snapshot, nil) {
		t.Fatal("successful verification is not a rollback")
	}
}

type sequencePlanner struct {
	*fakePlanner
	actuals     []any
	verifyIndex int
}

func (p *sequencePlanner) VerifyPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	if p.verifyIndex >= len(p.actuals) {
		return nil, errors.New("missing sequenced actual state")
	}
	p.actual = p.actuals[p.verifyIndex]
	p.verifyIndex++
	return p.fakePlanner.VerifyPlan(ctx, plan)
}

type missingAfterPlanner struct {
	*fakePlanner
}

func (p *missingAfterPlanner) VerifyPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	after, err := p.fakePlanner.VerifyPlan(ctx, plan)
	if err != nil {
		return after, err
	}
	return nil, nil
}

type missingRollbackAfterPlanner struct {
	*fakePlanner
}

func (p *missingRollbackAfterPlanner) RollbackPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error) {
	after, err := p.fakePlanner.RollbackPlan(ctx, plan)
	if err != nil {
		return after, err
	}
	return nil, nil
}

func TestRecoveryRejectsOperationEvidenceMismatch(t *testing.T) {
	obj := newFakeCR("Unknown", false)
	planner := newFakePlanner()
	planner.actual = int64(2)
	plan, err := planner.Plan(t.Context(), plannerOperation())
	if err != nil {
		t.Fatal(err)
	}
	setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 2, Before: &plan.Before, Desired: &plan.Desired}})
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("operation evidence mismatch must fail closed")
	}
	if got := stateForTest(t, fixture); got != string(StateUnknown) {
		t.Fatalf("state=%s, want Unknown", got)
	}
	if len(planner.calls) != 0 {
		t.Fatalf("mismatched evidence reached the executor: %v", planner.calls)
	}
}

func TestPlannedVerificationRequiresAfter(t *testing.T) {
	for _, state := range []string{"Pending", "Unknown"} {
		t.Run(state, func(t *testing.T) {
			obj := newFakeCR(state, false)
			planner := &missingAfterPlanner{fakePlanner: newFakePlanner()}
			if state == "Unknown" {
				planner.actual = int64(2)
				plan, err := planner.Plan(t.Context(), plannerOperation())
				if err != nil {
					t.Fatal(err)
				}
				setOperationEvidence(t, obj, []aegisv1.OperationEvidence{{Operation: 1, Before: &plan.Before, Desired: &plan.Desired}})
			}
			fixture := newJournalFixture(t, obj)
			fixture.reconciler.Executor = planner
			if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
				t.Fatal("missing after snapshot must not be committed")
			}
			cr := getCR(t, fixture.reconciler)
			if cr.Status.State != aegisv1.StateUnknown {
				t.Fatalf("state=%s, want Unknown", cr.Status.State)
			}
			if cr.Status.OperationEvidence[0].After != nil {
				t.Fatalf("missing after was fabricated: %+v", cr.Status.OperationEvidence[0].After)
			}
			wantExecutes := 0
			if state == "Pending" {
				wantExecutes = 1
			}
			if planner.executeCalls != wantExecutes || planner.rollbackCalls != 0 {
				t.Fatalf("execute=%d rollback=%d, want execute=%d rollback=0", planner.executeCalls, planner.rollbackCalls, wantExecutes)
			}
		})
	}
}

func TestPlannedRollbackRequiresAfter(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	planner := &missingRollbackAfterPlanner{fakePlanner: newFakePlanner()}
	fixture.reconciler.Executor = planner
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail:    func(event harness.Event) bool { return event.Type == harness.EventCheckpoint },
		err:     errors.New("checkpoint failed"),
	}
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("rollback without actual after must remain visible")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StatePartiallyRolledBack || cr.Status.Rollback.Result != "partial" {
		t.Fatalf("rollback without after claimed success: %+v", cr.Status)
	}
	if planner.rollbackCalls != 1 {
		t.Fatalf("rollback calls=%d, want 1", planner.rollbackCalls)
	}
}

func TestPlannedExecutionFirstBeforeDoesNotRollbackMultiOperation(t *testing.T) {
	obj := twoOperationCR(t, "Pending")
	planner := &sequencePlanner{fakePlanner: newFakePlanner(), actuals: []any{int64(1), int64(3)}}
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("first unchanged operation must not finish a multi-operation change")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateUnknown || cr.Status.ExecutedOps != 0 {
		t.Fatalf("state=%s executedOps=%d, want Unknown/0", cr.Status.State, cr.Status.ExecutedOps)
	}
	if planner.executeCalls != 1 || planner.rollbackCalls != 0 || planner.verifyIndex != 1 {
		t.Fatalf("execute=%d rollback=%d verify=%d, want 1/0/1", planner.executeCalls, planner.rollbackCalls, planner.verifyIndex)
	}
	assertReplicaValue(t, cr.Status.OperationEvidence[0].After.Payload, int64(1))
}

func TestPlannedExecutionPartialBeforeStaysUnknown(t *testing.T) {
	obj := twoOperationCR(t, "Pending")
	planner := &sequencePlanner{fakePlanner: newFakePlanner(), actuals: []any{int64(2), int64(1)}}
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("partial execution must not become a no-write rollback")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateUnknown || cr.Status.ExecutedOps != 1 {
		t.Fatalf("state=%s executedOps=%d, want Unknown/1", cr.Status.State, cr.Status.ExecutedOps)
	}
	if planner.executeCalls != 2 || planner.rollbackCalls != 0 || planner.verifyIndex != 2 {
		t.Fatalf("execute=%d rollback=%d verify=%d", planner.executeCalls, planner.rollbackCalls, planner.verifyIndex)
	}
	assertReplicaValue(t, cr.Status.OperationEvidence[0].After.Payload, int64(2))
	assertReplicaValue(t, cr.Status.OperationEvidence[1].After.Payload, int64(1))
}

func TestPlannedRecoveryMixedBeforeAndDesiredStaysUnknown(t *testing.T) {
	tests := []struct {
		name    string
		actuals []any
	}{
		{name: "earlier desired later before", actuals: []any{int64(2), int64(1)}},
		{name: "earlier before later desired", actuals: []any{int64(1), int64(3)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := twoOperationCR(t, "Unknown")
			planner := &sequencePlanner{fakePlanner: newFakePlanner(), actuals: tt.actuals}
			setOperationEvidence(t, obj, twoOperationEvidence(t, planner))
			fixture := newJournalFixture(t, obj)
			fixture.reconciler.Executor = planner
			if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
				t.Fatal("mixed actual state must remain Unknown")
			}
			cr := getCR(t, fixture.reconciler)
			if cr.Status.State != aegisv1.StateUnknown || cr.Status.ExecutedOps != 1 {
				t.Fatalf("state=%s executedOps=%d, want Unknown/1", cr.Status.State, cr.Status.ExecutedOps)
			}
			if planner.executeCalls != 0 || planner.rollbackCalls != 0 || planner.verifyIndex != 2 {
				t.Fatalf("execute=%d rollback=%d verify=%d", planner.executeCalls, planner.rollbackCalls, planner.verifyIndex)
			}
			for i, actual := range tt.actuals {
				if cr.Status.OperationEvidence[i].After == nil {
					t.Fatalf("operation %d has no actual after", i+1)
				}
				assertReplicaValue(t, cr.Status.OperationEvidence[i].After.Payload, actual)
			}
		})
	}
}

func TestPlannedRecoveryAllBeforeRollsBackWithoutWrite(t *testing.T) {
	obj := twoOperationCR(t, "Unknown")
	planner := &sequencePlanner{fakePlanner: newFakePlanner(), actuals: []any{int64(1), int64(1)}}
	setOperationEvidence(t, obj, twoOperationEvidence(t, planner))
	fixture := newJournalFixture(t, obj)
	fixture.reconciler.Executor = planner
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
		t.Fatal(err)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateRolledBack || cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "not-required" {
		t.Fatalf("unexpected all-before recovery: state=%s rollback=%+v", cr.Status.State, cr.Status.Rollback)
	}
	if planner.executeCalls != 0 || planner.rollbackCalls != 0 || planner.verifyIndex != 2 {
		t.Fatalf("execute=%d rollback=%d verify=%d", planner.executeCalls, planner.rollbackCalls, planner.verifyIndex)
	}
	for i := range cr.Status.OperationEvidence {
		assertReplicaValue(t, cr.Status.OperationEvidence[i].After.Payload, int64(1))
	}
}

func twoOperationCR(t *testing.T, state string) *unstructured.Unstructured {
	t.Helper()
	obj := newFakeCR(state, false)
	spec, ok := obj.Object["spec"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture spec")
	}
	operations, ok := spec["operations"].([]any)
	if !ok || len(operations) != 1 {
		t.Fatal("invalid fixture operations")
	}
	second, ok := runtime.DeepCopyJSONValue(operations[0]).(map[string]any)
	if !ok {
		t.Fatal("invalid second operation")
	}
	args, ok := second["args"].(map[string]any)
	if !ok {
		t.Fatal("invalid second operation args")
	}
	args["name"] = "other"
	args["replicas"] = int64(3)
	spec["operations"] = append(operations, second)
	return obj
}

func twoOperationEvidence(t *testing.T, planner PlanExecutor) []aegisv1.OperationEvidence {
	t.Helper()
	first, err := planner.Plan(t.Context(), plannerOperation())
	if err != nil {
		t.Fatal(err)
	}
	secondOperation := plannerOperation()
	secondOperation.Args["name"] = "other"
	secondOperation.Args["replicas"] = int64(3)
	second, err := planner.Plan(t.Context(), secondOperation)
	if err != nil {
		t.Fatal(err)
	}
	return []aegisv1.OperationEvidence{
		{Operation: 1, Before: &first.Before, Desired: &first.Desired},
		{Operation: 2, Before: &second.Before, Desired: &second.Desired},
	}
}

func plannerOperation() rollback.Operation {
	return rollback.Operation{Tool: "scale_deployment", Args: map[string]any{
		"namespace": "shop", "name": "payments", "replicas": int64(2), "from_replicas": int64(99),
	}}
}

func setOperationEvidence(t *testing.T, obj *unstructured.Unstructured, evidence []aegisv1.OperationEvidence) {
	t.Helper()
	status, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&aegisv1.ChangeRequestStatus{
		State: aegisv1.StateUnknown, OperationEvidence: evidence,
	})
	if err != nil {
		t.Fatal(err)
	}
	obj.Object["status"] = status
}

func assertReplicaValue(t *testing.T, payload map[string]any, want any) {
	t.Helper()
	spec, ok := payload["spec"].(map[string]any)
	if !ok {
		t.Fatalf("invalid payload: %+v", payload)
	}
	if got := spec["replicas"]; got != want {
		t.Fatalf("replicas=%v, want %v", got, want)
	}
}

var _ PlanExecutor = (*fakePlanner)(nil)
