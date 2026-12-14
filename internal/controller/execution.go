package controller

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/harness"
	"github.com/aegis-dev/aegis/internal/rollback"
)

// PlanExecutor 是声明式执行端口；before/desired 在写前持久化，after 由实际读回产生。
type PlanExecutor interface {
	Plan(ctx context.Context, op rollback.Operation) (rollback.ExecutionPlan, error)
	ExecutePlan(ctx context.Context, plan rollback.ExecutionPlan) error
	VerifyPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error)
	RollbackPlan(ctx context.Context, plan rollback.ExecutionPlan) (*aegisv1.ResourceSnapshot, error)
}

type executionStep struct {
	operation rollback.Operation
	before    *aegisv1.ResourceSnapshot
	execute   func() error
	verify    func() (*aegisv1.ResourceSnapshot, error)
	rollback  func() (*aegisv1.ResourceSnapshot, error)
}

func (r *Reconciler) execute(ctx context.Context, gvr schema.GroupVersionResource, cr *aegisv1.ChangeRequest) error {
	if cr.Spec.Approval.Required && cr.Status.Approval.State != "Approved" {
		from := State(cr.Status.State)
		setCondition(cr, "ApprovalRequired", metav1.ConditionFalse, "AwaitingApproval", "审批未通过，拒绝执行")
		return r.transitionStatus(ctx, gvr, cr, stateTransition{from: from, to: StateAwaitingApproval, reason: "approval-required"})
	}
	if r.Executor == nil {
		setCondition(cr, "ExecutorNotWired", metav1.ConditionFalse, "SafetyDefault", "Executor 未接线，拒绝执行写操作")
		cr.Status.ObservedGeneration = cr.Generation
		return r.updateStatus(ctx, gvr, cr)
	}
	if r.Journal == nil {
		journalErr := errors.New("journal is required for write execution")
		setCondition(cr, "JournalNotWired", metav1.ConditionFalse, "SafetyDefault", "journal 未接线，拒绝执行写操作")
		cr.Status.ObservedGeneration = cr.Generation
		return errors.Join(journalErr, r.updateStatus(ctx, gvr, cr))
	}
	steps, err := r.prepareExecution(ctx, cr)
	if err != nil {
		setCondition(cr, "PlanningFailed", metav1.ConditionFalse, "PlanningFailed", journalText(err.Error()))
		cr.Status.ObservedGeneration = cr.Generation
		return errors.Join(err, r.updateStatus(ctx, gvr, cr))
	}
	if err := r.transitionStatus(ctx, gvr, cr, stateTransition{
		from: State(cr.Status.State), to: StateExecuting, reason: "execute",
	}); err != nil {
		return err
	}
	executed := make([]int, 0, len(steps))
	for i, step := range steps {
		if err := step.execute(); err != nil {
			cr.Status.ExecutedOps = len(executed)
			return r.markUnknown(ctx, gvr, cr, err)
		}
		executed = append(executed, i)
		after, err := step.verify()
		if after != nil && i < len(cr.Status.OperationEvidence) {
			cr.Status.OperationEvidence[i].After = after
		}
		if err != nil {
			unchanged := beforeConfirmed(step, after, err)
			if unchanged && len(steps) == 1 {
				return r.rollbackUnchanged(ctx, gvr, cr)
			}
			cr.Status.ExecutedOps = len(executed)
			if unchanged {
				cr.Status.ExecutedOps--
			}
			return r.markUnknown(ctx, gvr, cr, err)
		}
		if err := r.recordJournal(cr, journalEvent{
			kind: harness.EventCheckpoint, from: StateExecuting, to: StateExecuting,
			reason: "operation-verified", operation: i + 1, tool: step.operation.Tool,
		}); err != nil {
			cr.Status.ExecutedOps = len(executed)
			outcome, rollbackErr := r.rollback(cr, steps, executed)
			statusErr := r.transitionStatus(ctx, gvr, cr, stateTransition{
				from: StateExecuting, to: outcome, reason: "checkpoint-failed",
			})
			return errors.Join(err, rollbackErr, statusErr)
		}
	}
	cr.Status.ExecutedOps = len(executed)
	cr.Status.Verification = aegisv1.Verification{Healthy: true}
	setCondition(cr, "Committed", metav1.ConditionTrue, "Verified", "执行并验证通过")
	return r.transitionStatus(ctx, gvr, cr, stateTransition{
		from: StateExecuting, to: StateCommitted, reason: "verified",
	})
}

func (r *Reconciler) prepareExecution(ctx context.Context, cr *aegisv1.ChangeRequest) ([]executionStep, error) {
	planner, ok := r.Executor.(PlanExecutor)
	if !ok {
		if len(cr.Status.OperationEvidence) > 0 {
			return nil, fmt.Errorf("plan executor required for recorded evidence")
		}
		return r.legacySteps(ctx, cr), nil
	}
	steps := make([]executionStep, 0, len(cr.Spec.Operations))
	evidence := make([]aegisv1.OperationEvidence, 0, len(cr.Spec.Operations))
	for i, changeOp := range cr.Spec.Operations {
		op := toRollbackOperation(changeOp)
		plan, err := planner.Plan(ctx, op)
		if err != nil {
			return nil, fmt.Errorf("plan operation %d: %w", i+1, err)
		}
		steps = append(steps, executionStep{
			operation: op,
			before:    &plan.Before,
			execute:   func() error { return planner.ExecutePlan(ctx, plan) },
			verify: func() (*aegisv1.ResourceSnapshot, error) {
				after, err := planner.VerifyPlan(ctx, plan)
				if err == nil && after == nil {
					err = errors.New("verify plan returned an empty after snapshot")
				}
				plan.After = after
				return after, err
			},
			rollback: func() (*aegisv1.ResourceSnapshot, error) {
				after, err := planner.RollbackPlan(ctx, plan)
				if err == nil && after == nil {
					err = errors.New("rollback plan returned an empty after snapshot")
				}
				return after, err
			},
		})
		evidence = append(evidence, aegisv1.OperationEvidence{
			Operation: i + 1, Before: &plan.Before, Desired: &plan.Desired,
		})
	}
	cr.Status.OperationEvidence = evidence
	return steps, nil
}

func (r *Reconciler) recoverySteps(ctx context.Context, cr *aegisv1.ChangeRequest) ([]executionStep, error) {
	if len(cr.Status.OperationEvidence) == 0 {
		return r.legacySteps(ctx, cr), nil
	}
	planner, ok := r.Executor.(PlanExecutor)
	if !ok {
		return nil, fmt.Errorf("plan executor required for recovery")
	}
	if len(cr.Status.OperationEvidence) != len(cr.Spec.Operations) {
		return nil, fmt.Errorf("operation evidence count mismatch")
	}
	steps := make([]executionStep, 0, len(cr.Spec.Operations))
	for i, changeOp := range cr.Spec.Operations {
		op := toRollbackOperation(changeOp)
		evidence := cr.Status.OperationEvidence[i]
		if evidence.Operation != i+1 {
			return nil, fmt.Errorf("operation %d has mismatched evidence index", i+1)
		}
		if evidence.Before == nil || evidence.Desired == nil {
			return nil, fmt.Errorf("operation %d has incomplete evidence", i+1)
		}
		plan := rollback.ExecutionPlan{
			Operation: op, Before: *evidence.Before, Desired: *evidence.Desired, After: evidence.After,
		}
		steps = append(steps, executionStep{
			operation: op,
			before:    evidence.Before,
			execute:   func() error { return errors.New("recovery must not execute") },
			verify: func() (*aegisv1.ResourceSnapshot, error) {
				after, err := planner.VerifyPlan(ctx, plan)
				if err == nil && after == nil {
					err = errors.New("verify plan returned an empty after snapshot")
				}
				plan.After = after
				return after, err
			},
			rollback: func() (*aegisv1.ResourceSnapshot, error) {
				after, err := planner.RollbackPlan(ctx, plan)
				if err == nil && after == nil {
					err = errors.New("rollback plan returned an empty after snapshot")
				}
				return after, err
			},
		})
	}
	return steps, nil
}

func (r *Reconciler) legacySteps(ctx context.Context, cr *aegisv1.ChangeRequest) []executionStep {
	steps := make([]executionStep, 0, len(cr.Spec.Operations))
	for _, changeOp := range cr.Spec.Operations {
		op := toRollbackOperation(changeOp)
		steps = append(steps, executionStep{
			operation: op,
			execute:   func() error { return r.Executor.Execute(ctx, op) },
			verify: func() (*aegisv1.ResourceSnapshot, error) {
				return nil, r.Executor.Verify(ctx, op)
			},
			rollback: func() (*aegisv1.ResourceSnapshot, error) {
				inverse := rollback.Generate(op)
				if !inverse.Reversible || inverse.Inverse == nil {
					return nil, fmt.Errorf("operation has no inverse")
				}
				return nil, r.Executor.Rollback(ctx, *inverse.Inverse)
			},
		})
	}
	return steps
}

func (r *Reconciler) verifyInFlight(ctx context.Context, gvr schema.GroupVersionResource, cr *aegisv1.ChangeRequest) error {
	if r.Executor == nil {
		setCondition(cr, "ActualStateCheckRequired", metav1.ConditionTrue, "InFlight", "Executing/Verifying 需先核对集群实际状态，不重复执行")
		setCondition(cr, "ExecutorNotWired", metav1.ConditionFalse, "SafetyDefault", "Executor 未接线，无法核对在途状态")
		return r.markUnknown(ctx, gvr, cr, errors.New("executor not wired"))
	}
	steps, err := r.recoverySteps(ctx, cr)
	if err != nil {
		return r.markUnknown(ctx, gvr, cr, err)
	}
	desiredOps := 0
	beforeOps := 0
	var beforeErr error
	for i, step := range steps {
		after, err := step.verify()
		if after != nil && i < len(cr.Status.OperationEvidence) {
			cr.Status.OperationEvidence[i].After = after
		}
		if err != nil {
			if beforeConfirmed(step, after, err) {
				beforeOps++
				if beforeErr == nil {
					beforeErr = err
				}
				continue
			}
			if cr.Status.ExecutedOps < desiredOps {
				cr.Status.ExecutedOps = desiredOps
			}
			setCondition(cr, "VerificationFailed", metav1.ConditionFalse, "Unhealthy", journalText(err.Error()))
			return r.markUnknown(ctx, gvr, cr, err)
		}
		desiredOps++
	}
	if len(steps) > 0 && beforeOps == len(steps) {
		return r.rollbackUnchanged(ctx, gvr, cr)
	}
	if beforeOps > 0 {
		if cr.Status.ExecutedOps < desiredOps {
			cr.Status.ExecutedOps = desiredOps
		}
		partialErr := fmt.Errorf("actual state is partially applied (%d desired, %d unchanged): %w", desiredOps, beforeOps, beforeErr)
		setCondition(cr, "VerificationFailed", metav1.ConditionFalse, "Unhealthy", journalText(partialErr.Error()))
		return r.markUnknown(ctx, gvr, cr, partialErr)
	}
	cr.Status.ExecutedOps = len(steps)
	cr.Status.Verification = aegisv1.Verification{Healthy: true}
	setCondition(cr, "ExecutionUncertain", metav1.ConditionFalse, "Recovered", "actual state verified")
	setCondition(cr, "Committed", metav1.ConditionTrue, "Recovered", "在途恢复核对通过")
	return r.transitionStatus(ctx, gvr, cr, stateTransition{
		from: State(cr.Status.State), to: StateCommitted, reason: "recovered",
	})
}

func beforeConfirmed(step executionStep, after *aegisv1.ResourceSnapshot, err error) bool {
	return err != nil && !apierrors.IsConflict(err) && step.before != nil && after != nil && step.before.Matches(after)
}

func (r *Reconciler) rollbackUnchanged(ctx context.Context, gvr schema.GroupVersionResource, cr *aegisv1.ChangeRequest) error {
	cr.Status.Rollback.Attempted = false
	cr.Status.Rollback.Result = "not-required"
	cr.Status.Verification.Healthy = false
	setCondition(cr, "RolledBack", metav1.ConditionTrue, "BeforeStateConfirmed", "实际状态与 preimage 一致，无需逆操作")
	return r.transitionStatus(ctx, gvr, cr, stateTransition{
		from: State(cr.Status.State), to: StateRolledBack, reason: "before-state-confirmed",
	})
}

func (r *Reconciler) rollback(cr *aegisv1.ChangeRequest, steps []executionStep, executed []int) (State, error) {
	if len(executed) == 0 {
		return State(cr.Status.State), nil
	}
	if err := r.recordJournal(cr, journalEvent{
		kind: harness.EventIntent, from: StateExecuting, to: StateRolledBack, reason: "rollback",
	}); err != nil {
		cr.Status.Rollback.Attempted = false
		cr.Status.Rollback.Result = "blocked"
		setCondition(cr, "RollbackBlocked", metav1.ConditionFalse, "JournalUnavailable", "journal 未持久化，未执行逆操作")
		return StatePartiallyRolledBack, err
	}
	cr.Status.Rollback.Attempted = true
	var rollbackErrors []error
	for i := len(executed) - 1; i >= 0; i-- {
		index := executed[i]
		after, err := steps[index].rollback()
		if after != nil && index < len(cr.Status.OperationEvidence) {
			cr.Status.OperationEvidence[index].After = after
		}
		if err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("rollback operation %d: %w", index, err))
		}
	}
	if len(rollbackErrors) == 0 {
		cr.Status.Rollback.Result = "ok"
		setCondition(cr, "RolledBack", metav1.ConditionTrue, "Rollback", "失败后逆序回滚成功")
		return StateRolledBack, nil
	}
	cr.Status.Rollback.Result = "partial"
	setCondition(cr, "RollbackPartial", metav1.ConditionFalse, "Rollback", "回滚不完整，需人工")
	return StatePartiallyRolledBack, errors.Join(rollbackErrors...)
}
