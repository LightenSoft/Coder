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
must refresh with `GetOperation` and, when needed,
`ReconcileOperation` before resubscribing.

Event payloads are engine-owned DTOs for assistant text, transient thinking
previews, tool activity, approvals, plan revisions, and operation state. Tool
arguments and results exposed to hosts are bounded and redacted previews.
Thinking and tool activity are presentation data, not durable transcript or
provider-history records. Event channels are receive-only to consumers and
close on subscription cancellation or service shutdown.

Approval requests are identified independently from tool-call IDs. A host
responds with an explicit approve or reject decision; it never receives or
writes an internal reply channel. Repeating the same decision is idempotent,
while changing a resolved decision is a conflict.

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
