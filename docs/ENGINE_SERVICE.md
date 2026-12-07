# Engine service contract

`internal/engine` defines the transport-neutral boundary for hosts of
Coder's local application engine. It is intentionally separate from
`internal/agent` (Agentic execution), `internal/runtime` (service
composition), `internal/tui` (terminal presentation), and the future
Tauri/NDJSON sidecar adapter.

The package contains only Go domain DTOs and the `EngineService` interface.
It does not import Agentic, Bubble Tea, Tauri bindings, JSON codecs, stdin/stdout,
or a network transport. A host adapter maps these stable types to its own
presentation or protocol types.

## Lifecycle

A service moves through `starting → ready` (or `degraded`), then
`stopping → stopped`. A failed start is reported to the caller and
reflected by health state. `Start` and `Close` are idempotent
and safe under concurrent calls. `Health` remains available before
startup and while shutdown is in progress.

After startup, all request methods require readiness. `Close(ctx)`
stops new work, requests cancellation of active operations, and waits for
owned work and resources to settle subject to the supplied context. The
service must not claim a clean shutdown when the context expires before
in-flight work has settled.

## Sessions

A session is a durable logical conversation scoped to one canonical workspace.
Creating a session persists it and makes it active. Resuming a session marks
it active, restores the visible user/assistant transcript, and reconciles the
durable execution journal. Closing a session marks it inactive but does not
delete its transcript, plan, or execution journal.

At most one prompt operation may be active for a session. Closing a session
with a non-terminal operation returns `CodeConflict`. Independent
sessions may be served concurrently, subject to implementation limits.

The visible transcript is distinct from provider protocol history and tool
activity. It contains only user and assistant messages. Recovery warnings and
uncertain tool outcomes are returned explicitly; they must not be presented as
confirmed successes.

`ListSessions` and `GetSessionRecoverySnapshot` return metadata only. A session summary
includes its stable 24-character hexadecimal ID, workspace/model metadata, a
redacted bounded display title, activation state, and a compact last-operation
snapshot. It never includes a prompt, provider history, transcript, raw tool
arguments, or local error causes. `GetSessionRecoverySnapshot` reports
`unknown` until the session has been resumed or a durable reconciliation
result is available. `ResumeSession` is the explicit operation that loads the
visible transcript and resolves the session's recovery state.

The logical session ID is stable across conversation resets. The Agentic
conversation generation ID may change when a user clears context; the runtime
resolves the current generation from the existing session JSONL journal and
imports its last known-good CLI history only when no Agentic journal exists.
This preserves the CLI session format rather than creating a desktop-specific
store.

After process restart, a prior non-terminal operation is restored as
`needs_reconciliation`. `ResumeSession` reconciles it against the durable
Agentic journal before allowing new prompts. A clean frontier or recorded
unknown tool outcomes becomes an `interrupted` operation with an explicit
recovery result. If reconciliation cannot establish a safe state, the session
remains `needs_reconciliation`, recovery is `needs_attention`, and prompt
submission remains blocked. The host can inspect the transcript and last
operation snapshot, but must not infer that uncertain side effects succeeded
or failed.

## Operations

A prompt submission includes a caller-generated idempotency key. Repeating the
same key and identical request returns the original operation. Reusing that key
for a different session or prompt returns `CodeConflict`. The service
assigns the operation ID and persists the accepted operation before reporting
acceptance.

The submission context controls acceptance only. After acceptance, the
operation runs under a service-owned context so a host disconnect does not
implicitly cancel it. `CancelOperation` is the explicit cancellation
path. Cancellation is cooperative and does not prove that a tool or external
side effect did not happen.

`GetOperation` is authoritative for the latest operation state.
The event stream is an observation channel, not a source of truth. Operations
may be queued, running, awaiting approval, cancelling, succeeded, failed,
cancelled, interrupted, or awaiting reconciliation. Interrupted operations
must be reconciled against the durable execution journal before any further
execution is allowed.

Reconciliation is conservative. If a tool handler started but its result was
not durably committed, the operation reports an uncertain outcome and the tool
must not be executed again automatically. The host should surface the warning
and let the user inspect the affected workspace or external system.

## Events and approvals

`SubscribeOperationEvents` observes one operation. Sequence numbers
increase monotonically within that operation. A subscriber may provide its
last observed sequence to continue from retained events. If that cursor is no
longer available, the service returns `CodeCursorExpired`; the host
must refresh with `GetOperation` before resubscribing. If the refreshed
operation is `awaiting_approval`, the host must call
`ListPendingApprovals` to recover the authoritative current pending set;
it must not rely on an approval event that may have aged out of the bounded
event window. When the operation is interrupted or needs reconciliation,
the host must use `ReconcileOperation` before further execution.

Event payloads are engine-owned DTOs for assistant text, transient thinking
previews, tool activity, approvals, plan revisions, and operation state. Tool
arguments and results exposed to hosts are bounded and redacted previews.
Thinking and tool activity are presentation data, not durable transcript or
provider-history records. Event channels are receive-only to consumers and
close on subscription cancellation or service shutdown.

Approval requests are identified by opaque, engine-generated IDs that
are independent of tool-call IDs. Each request is correlated to its owning
operation and session and includes a bounded, redacted argument preview,
risk metadata, state, and request/resolution timestamps. The host receives
only this DTO; it never receives or writes the internal reply channel.

A host responds through `RespondToApproval` with the approval ID, owning
operation ID, and an explicit `approve` or `reject` decision. The engine
validates the ID, operation ownership, decision, and current pending state
before releasing the waiting tool. Repeating the same decision is idempotent;
changing a resolved decision, resolving a cancelled request, or using an
unknown ID is rejected.

Pending approval records are owned by the running engine process, not by a
transport connection. If a desktop host disconnects, the operation continues
waiting and a replacement host can replay the pending approval from the
operation event stream and submit its decision. If the engine process itself
restarts, an operation that was awaiting approval becomes
`needs_reconciliation`. Its old in-memory approval request is no longer
resolvable, and the prompt is never restarted automatically. The host must
refresh the operation snapshot and follow the normal reconciliation flow
before further execution.

## Context, concurrency, and errors

Every method accepts a context and must return promptly when that context is
cancelled, except that accepted operations have the service-owned lifetime
described above. Service shutdown cancels every accepted operation.

Implementations are safe for concurrent method calls. The same session cannot
have multiple active prompt operations; different sessions may progress
concurrently. Approval responses, cancellation, and event subscriptions may
race with operation completion. State transitions must be serialized so only
one terminal result is committed.

`ServiceError` exposes stable codes (`invalid_argument`,
`not_found`, `already_exists`, `conflict`,
`failed_precondition`, `permission_denied`,
`unavailable`, `cancelled`, `deadline_exceeded`,
`cursor_expired`, and `internal`). Host adapters translate
these codes to transport-specific errors. The wrapped cause is local
diagnostic context and must not cross the transport boundary.
