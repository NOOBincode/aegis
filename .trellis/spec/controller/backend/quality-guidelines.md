# Quality Guidelines

> Code quality standards for backend development.

---

## Overview

<!--
Document your project's quality standards here.

Questions to answer:
- What patterns are forbidden?
- What linting rules do you enforce?
- What are your testing requirements?
- What code review standards apply?
-->

(To be filled by the team)

---

## Forbidden Patterns

<!-- Patterns that should never be used and why -->

(To be filled by the team)

---

## Required Patterns

- A configured `Executor` requires a configured journal. Do not allow a nil-journal write path, including alternate assembly paths.
- Persist the transition intent, the CR status, and the persisted `Executing` event before calling the executor. A failure in any of these steps blocks the target write.
- If execution or verification is uncertain, enter or remain `Unknown`. Never commit or roll back solely because of a generic error. Recover `Unknown` only by verifying the desired state without `Execute`; automatic rollback requires a real preimage.
- Production scale writes require `PlanExecutor` and SSA with `fieldManager=aegis` and `Force=false`. Persist before/desired before writing, record actual after, and never treat `from_replicas` as the rollback preimage. Payloads for scale contain only `spec.replicas`.
- Verification recomputes the complete desired manifest hash and examines every Apply owner, not only replicas or the first owner. A successful Verify/Rollback must return a non-nil actual after. Reject tampered desired/after evidence before any write. Evidence hashes are not signatures; the single status writer and RBAC remain the trust boundary.
- Multi-operation recovery distinguishes all-before, all-desired, and mixed actual states. Only all-before permits a no-write rollback; only all-desired permits Committed. A first unchanged operation must not report a multi-operation change as rolled back.
- A checkpoint failure after an operation stops subsequent operations and enters the inverse-rollback path. Never convert it to `Committed`.
- A rollback intent must be durable before inverse operations. If it cannot be persisted, block the inverse and mark manual intervention rather than claiming rollback success.
- A terminal result write must be retryable without re-executing the change. Use the persisted `JournalRecorded` condition for the generation/state to deduplicate recovery; do not add an in-memory recovery authority.
- Journal payloads contain bounded, sanitized summaries only. Do not write raw operation args, intents, notes, secrets, or upstream error bodies. Recovery must not read journal entries to decide execution.

---

## Testing Requirements

- Run `make test-harness` for the real-file journal, fake API failures, rollback paths, recovery boundaries, and canonical golden comparison.
- Golden fixtures under `testdata/harness/` retain real sequence numbers and checksum chains. Never regenerate them automatically after a failure.
- Run `make test-envtest` for real SSA ownership, conflict, preimage, and recovery verification. Missing binaries or a failed assertion is a failure, never a skip.
- Run `make test` for all modules with the race detector. Fake tests are not a substitute for envtest or process kill-recovery.

---

## Code Review Checklist

- Trace each target write through status and journal persistence, including failure after an operation and failure before an inverse.
- Check that status errors and journal errors remain visible and that no failure path silently continues to `Committed`.
- Confirm recovery reads CR spec/status and actual cluster state only.
- `internal/controller` remains an L2 package: AI-generated changes require line-by-line human review with the reviewer identified in the PR.
