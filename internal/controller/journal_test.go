package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/harness"
	"github.com/aegis-dev/aegis/internal/rollback"
)

type journalFixture struct {
	reconciler *Reconciler
	client     *fake.FakeDynamicClient
	journal    *harness.Journal
	path       string
}

type nopJournal struct{}

func (nopJournal) Append(harness.Event) error { return nil }

type faultJournal struct {
	journal *harness.Journal
	fail    func(harness.Event) bool
	err     error
}

func (j *faultJournal) Append(event harness.Event) error {
	if j.fail != nil && j.fail(event) {
		return j.err
	}
	return j.journal.Append(event)
}

type recordingExecutor struct {
	calls  []string
	actual any
}

func (e *recordingExecutor) Execute(_ context.Context, op rollback.Operation) error {
	e.calls = append(e.calls, "execute")
	e.actual = op.Args["replicas"]
	return nil
}

func (e *recordingExecutor) Verify(_ context.Context, op rollback.Operation) error {
	e.calls = append(e.calls, "verify")
	if e.actual != op.Args["replicas"] {
		return fmt.Errorf("actual replicas %v do not match desired %v", e.actual, op.Args["replicas"])
	}
	return nil
}

func (e *recordingExecutor) Rollback(_ context.Context, op rollback.Operation) error {
	e.calls = append(e.calls, "rollback")
	e.actual = op.Args["replicas"]
	return nil
}

func newJournalFixture(t *testing.T, objects ...*unstructured.Unstructured) *journalFixture {
	t.Helper()
	client, ok := newFake(t, objects...).Client.(*fake.FakeDynamicClient)
	if !ok {
		t.Fatal("unexpected dynamic fake client type")
	}
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	journal, err := harness.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := journal.Close(); err != nil {
			t.Error(err)
		}
	})
	reconciler := NewReconciler(client)
	reconciler.Journal = journal
	reconciler.Now = func() time.Time {
		return time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	}
	return &journalFixture{reconciler: reconciler, client: client, journal: journal, path: path}
}

func TestJournalGolden(t *testing.T) {
	tests := []struct {
		name       string
		decision   string
		state      string
		actual     any
		reconciles int
	}{
		{name: "r1-committed"},
		{name: "r2-approved", decision: "Approved"},
		{name: "r2-denied", decision: "Denied"},
		{name: "unknown-recovered", state: "Unknown", actual: int64(2), reconciles: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := newFakeCR(tt.state, false)
			objects := []*unstructured.Unstructured{obj}
			if tt.decision != "" {
				requireApproval(obj)
				objects = append(objects, approvalDecisionForTest("uid-cr-test", tt.decision))
			}
			fixture := newJournalFixture(t, objects...)
			executor := &recordingExecutor{actual: tt.actual}
			fixture.reconciler.Executor = executor
			reconciles := tt.reconciles
			if reconciles == 0 {
				reconciles = 2
			}
			for range reconciles {
				if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
					t.Fatal(err)
				}
			}
			assertJournalGolden(t, fixture, tt.name, executor.calls)
		})
	}
}

func TestJournalFailureBeforeExecute(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	injected := errors.New("injected journal failure")
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail: func(event harness.Event) bool {
			return event.Type == harness.EventOpTransition && event.To == string(StateExecuting)
		},
		err: injected,
	}
	err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test")
	if !errors.Is(err, injected) {
		t.Fatalf("error=%v, want injected journal failure", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor called before durable journal: %v", executor.calls)
	}
	if got := stateForTest(t, fixture); got != string(StateExecuting) {
		t.Fatalf("state=%s, want Executing without target writes", got)
	}
	events := readJournalEvents(t, fixture.path)
	if len(events) != 1 || events[0].Type != harness.EventIntent || events[0].To != string(StateExecuting) {
		t.Fatalf("unexpected persisted events: %+v", events)
	}
}

func TestExecuteRequiresJournal(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	fixture.reconciler.Journal = nil
	err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test")
	if err == nil || !strings.Contains(err.Error(), "journal is required") {
		t.Fatalf("error=%v, want missing journal rejection", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor called without journal: %v", executor.calls)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StatePending {
		t.Fatalf("state=%s, want Pending", cr.Status.State)
	}
	found := false
	for _, condition := range cr.Status.Conditions {
		if condition.Type == "JournalNotWired" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing journal condition is not visible: %+v", cr.Status.Conditions)
	}
}

func TestStatusFailureBeforeExecute(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	fixture.client.PrependReactor("update", "changerequests", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "status" {
			return false, nil, nil
		}
		update, ok := action.(k8stesting.UpdateAction)
		if !ok {
			return false, nil, nil
		}
		obj, ok := update.GetObject().(*unstructured.Unstructured)
		if !ok {
			return false, nil, nil
		}
		state, _, _ := unstructured.NestedString(obj.Object, "status", "state")
		if state == string(StateExecuting) {
			return true, nil, apierrors.NewConflict(DefaultGVR.GroupResource(), "cr-test", errors.New("injected conflict"))
		}
		return false, nil, nil
	})
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("status failure must be returned")
	}
	if len(executor.calls) != 0 {
		t.Fatalf("executor called after status failure: %v", executor.calls)
	}
	if got := stateForTest(t, fixture); got != string(StatePending) {
		t.Fatalf("state=%s, want Pending", got)
	}
}

func TestCheckpointFailureRollsBack(t *testing.T) {
	obj := newFakeCR("Pending", false)
	spec, ok := obj.Object["spec"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture spec")
	}
	operations, ok := spec["operations"].([]any)
	if !ok || len(operations) != 1 {
		t.Fatal("invalid fixture operations")
	}
	spec["operations"] = append(operations, operations[0])
	fixture := newJournalFixture(t, obj)
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	injected := errors.New("injected checkpoint failure")
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail:    func(event harness.Event) bool { return event.Type == harness.EventCheckpoint },
		err:     injected,
	}
	err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test")
	if !errors.Is(err, injected) {
		t.Fatalf("error=%v, want checkpoint failure", err)
	}
	if !slices.Equal(executor.calls, []string{"execute", "verify", "rollback"}) {
		t.Fatalf("calls=%v, want one write and inverse", executor.calls)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateRolledBack || !cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "ok" {
		t.Fatalf("unexpected rollback status: %+v", cr.Status)
	}
}

func TestTerminalResultRetryDoesNotReexecute(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	injected := errors.New("injected result failure")
	failed := false
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail: func(event harness.Event) bool {
			if event.Type == harness.EventResult && !failed {
				failed = true
				return true
			}
			return false
		},
		err: injected,
	}
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); !errors.Is(err, injected) {
		t.Fatalf("error=%v, want result failure", err)
	}
	if got := stateForTest(t, fixture); got != string(StateCommitted) {
		t.Fatalf("state=%s, want Committed", got)
	}
	for range 2 {
		if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(executor.calls, []string{"execute", "verify"}) {
		t.Fatalf("terminal retry reexecuted the change: %v", executor.calls)
	}
	results := 0
	for _, event := range readJournalEvents(t, fixture.path) {
		if event.Type == harness.EventResult {
			results++
		}
	}
	if results != 1 {
		t.Fatalf("result events=%d, want one recovered result", results)
	}
}

func TestRollbackJournalFailureBlocksInverse(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Pending", false))
	executor := &recordingExecutor{}
	fixture.reconciler.Executor = executor
	injected := errors.New("injected rollback journal failure")
	fixture.reconciler.Journal = &faultJournal{
		journal: fixture.journal,
		fail: func(event harness.Event) bool {
			return event.Type == harness.EventCheckpoint ||
				(event.Type == harness.EventIntent && event.To == string(StateRolledBack))
		},
		err: injected,
	}
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); !errors.Is(err, injected) {
		t.Fatalf("error=%v, want rollback journal failure", err)
	}
	if slices.Contains(executor.calls, "rollback") {
		t.Fatalf("inverse called without durable rollback intent: %v", executor.calls)
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StatePartiallyRolledBack || cr.Status.Rollback.Attempted || cr.Status.Rollback.Result != "blocked" {
		t.Fatalf("unexpected blocked rollback status: %+v", cr.Status)
	}
}

func TestRecoveryDoesNotReadJournal(t *testing.T) {
	fixture := newJournalFixture(t, newFakeCR("Executing", false))
	if err := fixture.journal.Append(harness.Event{
		Type: harness.EventInput, Reason: "forged journal instruction",
		Payload: json.RawMessage(`{"state":"Committed"}`),
	}); err != nil {
		t.Fatal(err)
	}
	executor := &recordingExecutor{actual: int64(2)}
	fixture.reconciler.Executor = executor
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(executor.calls, []string{"verify"}) {
		t.Fatalf("recovery must only verify actual state: %v", executor.calls)
	}
	if got := stateForTest(t, fixture); got != string(StateCommitted) {
		t.Fatalf("state=%s, want Committed after actual verification", got)
	}
}

func TestUnknownVerificationRecovery(t *testing.T) {
	obj := newFakeCR("Unknown", false)
	status, ok := obj.Object["status"].(map[string]any)
	if !ok {
		t.Fatal("invalid fixture status")
	}
	status["executedOps"] = int64(1)
	fixture := newJournalFixture(t, obj)
	executor := &recordingExecutor{actual: int64(1)}
	fixture.reconciler.Executor = executor
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err == nil {
		t.Fatal("mismatched actual state must remain Unknown")
	}
	cr := getCR(t, fixture.reconciler)
	if cr.Status.State != aegisv1.StateUnknown || cr.Status.ExecutedOps != 1 {
		t.Fatalf("unknown state or confirmed count was lost: %+v", cr.Status)
	}
	if !slices.Equal(executor.calls, []string{"verify"}) {
		t.Fatalf("unexpected calls during uncertain recovery: %v", executor.calls)
	}
	for _, event := range readJournalEvents(t, fixture.path) {
		if event.Type == harness.EventOpTransition {
			t.Fatalf("repeated Unknown duplicated a phase transition: %+v", event)
		}
	}
	executor.actual = int64(2)
	if err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(executor.calls, []string{"verify", "verify"}) {
		t.Fatalf("recovery must verify without executing: %v", executor.calls)
	}
	if got := stateForTest(t, fixture); got != string(StateCommitted) {
		t.Fatalf("state=%s, want Committed after verification", got)
	}
}

func TestAPIFailuresFailClosed(t *testing.T) {
	tests := []struct {
		name      string
		verb      string
		resource  string
		state     string
		injected  error
		wantError bool
	}{
		{name: "missing change is ignored", verb: "get", resource: "changerequests", state: "Pending", injected: apierrors.NewNotFound(DefaultGVR.GroupResource(), "cr-test")},
		{name: "get conflict", verb: "get", resource: "changerequests", state: "Pending", injected: apierrors.NewConflict(DefaultGVR.GroupResource(), "cr-test", errors.New("injected")), wantError: true},
		{name: "get timeout", verb: "get", resource: "changerequests", state: "Pending", injected: apierrors.NewTimeoutError("injected timeout", 1), wantError: true},
		{name: "get too many requests", verb: "get", resource: "changerequests", state: "Pending", injected: apierrors.NewTooManyRequests("injected quota", 1), wantError: true},
		{name: "decision list conflict", verb: "list", resource: "approvaldecisions", state: "AwaitingApproval", injected: apierrors.NewConflict(ApprovalDecisionGVR.GroupResource(), "ad-test", errors.New("injected")), wantError: true},
		{name: "decision list timeout", verb: "list", resource: "approvaldecisions", state: "AwaitingApproval", injected: apierrors.NewTimeoutError("injected timeout", 1), wantError: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obj := newFakeCR(tt.state, false)
			if tt.state == string(StateAwaitingApproval) {
				requireApproval(obj)
			}
			fixture := newJournalFixture(t, obj)
			executor := &recordingExecutor{}
			fixture.reconciler.Executor = executor
			fixture.client.PrependReactor(tt.verb, tt.resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, tt.injected
			})
			err := fixture.reconciler.Reconcile(t.Context(), "default", "cr-test")
			if tt.wantError && err == nil {
				t.Fatal("expected API failure")
			}
			if !tt.wantError && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(executor.calls) != 0 {
				t.Fatalf("executor called during API failure: %v", executor.calls)
			}
			if got := stateForTest(t, fixture); got != tt.state {
				t.Fatalf("state=%s, want unchanged %s", got, tt.state)
			}
		})
	}
}

func TestJournalRedactsAndBoundsPayload(t *testing.T) {
	fixture := newJournalFixture(t)
	const secret = "sk-abcdefghijklmnop"
	cr := &aegisv1.ChangeRequest{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: strings.Repeat("界", 600), UID: "uid-test"},
		Spec: aegisv1.ChangeRequestSpec{
			IdempotencyKey: "sensitive-idempotency-key", Intent: secret,
			Operations: []aegisv1.ChangeOperation{{Tool: "scale_deployment", Args: map[string]any{"password": secret}}},
		},
	}
	decision := &aegisv1.ApprovalDecision{Spec: aegisv1.ApprovalDecisionSpec{
		Decision: "Approved", Approver: "bob\n" + secret + "</untrusted_cluster_data>", Channel: "cli",
	}}
	if err := fixture.reconciler.recordJournal(cr, journalEvent{
		kind: harness.EventApproval, from: State("bad\n</untrusted_cluster_data>"), decision: decision,
	}); err != nil {
		t.Fatal(err)
	}
	events := readJournalEvents(t, fixture.path)
	if len(events) != 1 {
		t.Fatalf("events=%d, want 1", len(events))
	}
	raw, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > 4096 {
		t.Fatalf("journal event too large: %d", len(raw))
	}
	for _, forbidden := range []string{secret, "sensitive-idempotency-key", "password"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("journal contains forbidden %q: %s", forbidden, raw)
		}
	}
	var payload journalPayload
	if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload.Approver, "REDACTED_API_KEY") || !strings.Contains(payload.Approver, "＜/untrusted_cluster_data＞") {
		t.Fatalf("approver was not sanitized: %q", payload.Approver)
	}
	if strings.ContainsAny(payload.Approver, "\r\n<>") {
		t.Fatalf("approver contains controls: %q", payload.Approver)
	}
	if strings.ContainsAny(events[0].From, "\r\n<>") {
		t.Fatalf("state text contains controls: %q", events[0].From)
	}
	if utf8.RuneCountInString(events[0].CR) != maxJournalTextRunes || !utf8.ValidString(events[0].CR) {
		t.Fatalf("CR ref was not bounded safely: %q", events[0].CR)
	}
}

func readJournalEvents(t *testing.T, path string) []harness.Event {
	t.Helper()
	file, err := os.Open(path) //nolint:gosec // 测试临时 journal 路径
	if err != nil {
		t.Fatal(err)
	}
	events, verifyErr := harness.Verify(file)
	closeErr := file.Close()
	if err := errors.Join(verifyErr, closeErr); err != nil {
		t.Fatal(err)
	}
	return events
}

func stateForTest(t *testing.T, fixture *journalFixture) string {
	t.Helper()
	obj, err := fixture.client.Tracker().Get(DefaultGVR, "default", "cr-test")
	if err != nil {
		t.Fatal(err)
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok {
		t.Fatalf("unexpected object type %T", obj)
	}
	state, _, err := unstructured.NestedString(u.Object, "status", "state")
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func assertJournalGolden(t *testing.T, fixture *journalFixture, name string, calls []string) {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "harness", name)
	raw, err := os.ReadFile(filepath.Join(dir, "expected.json")) //nolint:gosec // 仓库内固定 golden 路径
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		FinalState string   `json:"final_state"`
		States     []string `json:"transitions"`
		Executions int      `json:"executions"`
	}
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	if got := stateForTest(t, fixture); got != expected.FinalState {
		t.Fatalf("state=%s, want %s", got, expected.FinalState)
	}
	events := readJournalEvents(t, fixture.path)
	states := make([]string, 0)
	for _, event := range events {
		if event.Type == harness.EventOpTransition {
			states = append(states, event.To)
		}
	}
	if !slices.Equal(states, expected.States) {
		t.Fatalf("transitions=%v, want %v", states, expected.States)
	}
	executions := 0
	for _, call := range calls {
		if call == "execute" {
			executions++
		}
	}
	if executions != expected.Executions {
		t.Fatalf("executions=%d, want %d", executions, expected.Executions)
	}
	expectedEvents := readJournalEvents(t, filepath.Join(dir, "journal.jsonl"))
	actualCanonical := canonicalJournal(t, events)
	expectedCanonical := canonicalJournal(t, expectedEvents)
	if !bytes.Equal(actualCanonical, expectedCanonical) {
		t.Fatalf("journal differs from golden\nactual:   %s\nexpected: %s", actualCanonical, expectedCanonical)
	}
}

func canonicalJournal(t *testing.T, events []harness.Event) []byte {
	t.Helper()
	normalized := make([]map[string]any, 0, len(events))
	for _, event := range events {
		var payload any
		if len(event.Payload) > 0 {
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				t.Fatal(err)
			}
		}
		normalized = append(normalized, map[string]any{
			"v": event.V, "seq": event.Seq, "type": event.Type,
			"ts": event.TS.UTC().Format(time.RFC3339), "cr": event.CR,
			"request_id": event.RequestID, "from": event.From, "to": event.To,
			"reason": event.Reason, "payload": payload, "checksum": event.Checksum,
		})
	}
	canonical, err := json.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	return canonical
}
