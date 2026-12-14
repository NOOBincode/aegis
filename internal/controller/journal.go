package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	aegisv1 "github.com/aegis-dev/aegis/api/v1alpha1"
	"github.com/aegis-dev/aegis/internal/harness"
	"github.com/aegis-dev/aegis/internal/redact"
	"github.com/aegis-dev/aegis/internal/sanitize"
)

const maxJournalTextRunes = 512

// JournalAppender 是 controller 只追加审计事件的端口；恢复路径不读取它。
type JournalAppender interface {
	Append(harness.Event) error
}

type journalEvent struct {
	kind      harness.EventType
	from      State
	to        State
	reason    string
	operation int
	tool      string
	decision  *aegisv1.ApprovalDecision
}

type stateTransition struct {
	from   State
	to     State
	reason string
}

type journalPayload struct {
	UID        string `json:"uid"`
	Generation int64  `json:"generation"`
	Operations int    `json:"operations"`
	Operation  int    `json:"operation,omitempty"`
	Tool       string `json:"tool,omitempty"`
	Decision   string `json:"decision,omitempty"`
	Approver   string `json:"approver,omitempty"`
	Channel    string `json:"channel,omitempty"`
}

func (r *Reconciler) transitionStatus(ctx context.Context, gvr schema.GroupVersionResource, cr *aegisv1.ChangeRequest, tr stateTransition) error {
	intentErr := r.recordJournal(cr, journalEvent{kind: harness.EventIntent, from: tr.from, to: tr.to, reason: tr.reason})
	cr.Status.State = aegisv1.ChangeRequestState(tr.to)
	cr.Status.ObservedGeneration = cr.Generation
	statusErr := r.updateStatus(ctx, gvr, cr)
	if err := errors.Join(intentErr, statusErr); err != nil {
		return fmt.Errorf("persist transition %s -> %s: %w", tr.from, tr.to, err)
	}
	if err := r.recordJournal(cr, journalEvent{kind: harness.EventOpTransition, from: tr.from, to: tr.to, reason: tr.reason}); err != nil {
		return err
	}
	if !IsTerminal(tr.to) && tr.to != StatePartiallyRolledBack {
		return nil
	}
	return r.recordTerminalResult(ctx, gvr, cr, tr)
}

// recordTerminalResult 用 CR status 标记已记录的结果，避免重试或重启重复补记。
func (r *Reconciler) recordTerminalResult(ctx context.Context, gvr schema.GroupVersionResource, cr *aegisv1.ChangeRequest, tr stateTransition) error {
	if r.Journal == nil || hasTerminalResult(cr, tr.to) {
		return nil
	}
	if err := r.recordJournal(cr, journalEvent{kind: harness.EventResult, from: tr.from, to: tr.to, reason: tr.reason}); err != nil {
		return err
	}
	setCondition(cr, "JournalRecorded", metav1.ConditionTrue, "ResultRecorded", "result="+string(tr.to))
	return r.updateStatus(ctx, gvr, cr)
}

func hasTerminalResult(cr *aegisv1.ChangeRequest, state State) bool {
	for _, condition := range cr.Status.Conditions {
		if condition.Type == "JournalRecorded" && condition.Status == metav1.ConditionTrue &&
			condition.ObservedGeneration == cr.Generation && condition.Message == "result="+string(state) {
			return true
		}
	}
	return false
}

func (r *Reconciler) recordJournal(cr *aegisv1.ChangeRequest, event journalEvent) error {
	if r.Journal == nil {
		return nil
	}
	if cr == nil {
		return fmt.Errorf("journal change request is nil")
	}
	payload := journalPayload{
		UID: journalText(string(cr.UID)), Generation: cr.Generation, Operations: len(cr.Spec.Operations),
		Operation: event.operation, Tool: journalText(event.tool),
	}
	if event.decision != nil {
		payload.Decision = journalText(event.decision.Spec.Decision)
		payload.Approver = journalText(event.decision.Spec.Approver)
		payload.Channel = journalText(event.decision.Spec.Channel)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode journal payload: %w", err)
	}
	requestID := sha256.Sum256([]byte(cr.Spec.IdempotencyKey))
	ev := harness.Event{
		Type: event.kind, TS: r.now(), CR: journalText(cr.Namespace + "/" + cr.Name),
		RequestID: "sha256:" + hex.EncodeToString(requestID[:]),
		From:      journalText(string(event.from)), To: journalText(string(event.to)),
		Reason: journalText(event.reason), Payload: encoded,
	}
	if err := r.Journal.Append(ev); err != nil {
		return fmt.Errorf("append journal %s for %s/%s: %w", event.kind, cr.Namespace, cr.Name, err)
	}
	return nil
}

func (r *Reconciler) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func journalText(value string) string {
	value, _ = redact.String(value)
	value = sanitize.Neutralize(value)
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	runes := []rune(value)
	if len(runes) > maxJournalTextRunes {
		return string(runes[:maxJournalTextRunes])
	}
	return value
}
