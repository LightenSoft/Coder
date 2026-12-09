# Coder Engine Sidecar Protocol

This document is the normative wire contract for the local `coder-engine`
process and its host (the Tauri application). Transport is process stdin/stdout
only. No TCP, HTTP, WebSocket, or arbitrary local-network listener is introduced.

## Identity and versioning

- Protocol identifier: `coder.engine`
- Initial protocol version: `1.0` (major `1`, minor `0`)
- Maximum encoded message size: 1 MiB, excluding terminating LF.
- Encoding: UTF-8 JSON, one object per line (NDJSON).

The protocol version is independent of the binary version in the startup record.
A major version changes when compatibility breaks. A minor version may add
optional fields or capabilities but must not change existing semantics. An
implementation rejects a different major version and a minor version newer
than it supports.

Unknown envelope fields are rejected. New optional semantics belong in
method/event payloads and must be gated by negotiated capabilities. Unknown
optional capabilities are ignored. An unknown required capability rejects
initialization with `unsupported_capability`; it is never silently treated as
supported.

## Process startup and stream ownership

1. The host starts `coder-engine` and reads one bootstrap readiness record
   from stdout. It is a bootstrap prelude, not a request/response envelope:
   `type` is `ready`, `protocol` is `coder.engine`, and `protocol_version`
   advertises the engine's protocol version. The existing `version` field is
   the binary version.
2. After readiness, the host sends `initialize` as its first request on stdin.
   Its `params` contain the client identity, supported versions, and requested
   capabilities.
3. The engine selects a compatible version and returns an initialize result,
   or a typed protocol error and does not proceed with application requests.
4. Only after successful initialization may the host send ordinary requests.
   Engine events may be interleaved with responses and are correlated by event
   sequence, not by a request ID.

Stdout is exclusively machine-readable bootstrap and protocol output. Logs,
diagnostics, stack traces, and human-readable errors belong on stderr. The host
must not write diagnostics to engine stdout. Concurrent writes to either stream
must be serialized by the stream owner.

After initialization, the Go headless dispatcher accepts the lifecycle,
session, operation, event-subscription and approval methods listed below.
Initialization returns only the intersection of capabilities requested by the
host and implemented by the engine. Health responses expose the
transport-neutral engine health snapshot. Shutdown acknowledges the request,
cancels event subscriptions and begins bounded runtime cleanup.

## Common message envelope

Every post-bootstrap message has these common fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `protocol` | string | Exactly `coder.engine` |
| `version` | object | `{ "major": 1, "minor": 0 }` |
| `type` | string | `request`, `response`, `error`, or `event` |

### Request (host → engine)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "request",
  "id": "req-001",
  "method": "initialize",
  "params": {
    "client": {"name": "coder-ide", "version": "dev"},
    "supported_versions": [{"major": 1, "minor": 0}],
    "capabilities": []
  }
}
```

`id` is a non-empty opaque string up to 128 characters. `method` is a
non-empty method name. `params` must be a JSON object. The host must not reuse
an outstanding request ID. Request ID generation and in-flight request
management are transport responsibilities.

### Successful response (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "response",
  "id": "req-001",
  "result": {
    "server": {"name": "coder-engine", "version": "dev"},
    "protocol_version": {"major": 1, "minor": 0},
    "capabilities": []
  }
}
```

The response `id` exactly matches the request ID. `result` is one valid JSON
value and may be `null` for methods that return no value.

### Error response (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "error",
  "id": "req-001",
  "error": {
    "code": "unsupported_capability",
    "message": "required capability is not supported",
    "retryable": false
  }
}
```

Error codes are stable machine-readable identifiers. Messages are safe for the
peer to display. Local causes, stack traces, credentials, and arbitrary
diagnostic context must not cross the boundary. Optional `details` is a JSON
object containing bounded, non-sensitive structured context.

### Event (engine → host)

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "event",
  "name": "engine.state",
  "sequence": 1,
  "payload": {"state": "ready"}
}
```

Events have no request ID. `sequence` is a positive, monotonically increasing
process-level sequence. A host detects gaps and refreshes authoritative state
rather than assuming that the event stream is a durable source of truth.

## Initialization and capability negotiation

The host's first request must use method `initialize`. Its parameters contain:

- `client`: non-empty `name` and application `version`.
- `supported_versions`: non-empty list of protocol versions understood by
  the host.
- `capabilities`: list of `{ "name": "...", "required": true|false }`.

The engine chooses the highest client-advertised minor version that has the
same supported major and is no newer than the engine implementation. If no
compatible major or minor exists, initialization fails with
`unsupported_version`. Duplicate versions or capability names are invalid.

The initialize result returns engine identity, selected `protocol_version`,
and the intersection of requested and supported capabilities. If a required
capability is unsupported, initialization fails with `unsupported_capability`.
Unknown optional capabilities are omitted from the result. The host must treat
only returned capabilities as enabled.

The dispatcher advertises `health.get`, `shutdown`, session lifecycle and
recovery, operation submission/status/cancellation/reconciliation, event
subscriptions, approval listing/response, durable planning reads/decisions/
amendments/status changes, provider/model inspection and selection, and usage
report/export as supported capabilities. The host must request only
capabilities it knows how to consume and must use only the methods returned by
negotiation.

### Lifecycle control methods

- `health.get` takes an empty object and returns the engine's current service
  state, binary version, workspace, startup time and active operation count.
- `shutdown` takes an empty object, acknowledges with
  `{ "stopping": true }`, and starts bounded engine resource cleanup.
  Closing stdin without a partial frame is also treated as a graceful host
  disconnect and starts the same cleanup path.

The host must not restart a crashed process automatically and replay requests.
It should surface the exit state and require an explicit restart so operation
reconciliation can run before further work is submitted.



## Engine RPC method contract (P3-11, P4-01, P4-02 and P4-03)

The desktop method surface exposes the existing `engine.EngineService`
operations. The Go engine remains authoritative for session state, operation
acceptance, idempotency, event history, approvals and recovery. The host must
not reproduce those rules.

### Negotiated capabilities and methods

The host requests the following capabilities during `initialize`. Each
capability name is also the method name used in the request envelope.

| Capability / method | Params | Successful result |
| --- | --- | --- |
| `sessions.list` | `{}` | Array of session summaries |
| `sessions.create` | `{"model"?: string}` | Created session summary |
| `sessions.resume` | `{"session_id": string}` | Session, visible transcript and recovery result |
| `sessions.checkpoints.list` | `{"session_id": string}` | Up to 50 newest conversation checkpoint metadata records; no saved history payloads |
| `sessions.checkpoints.restore` | `{"session_id": string, "checkpoint_id": string, "expected_last_operation_id": string}` | Forked session summary, selected transcript, checkpoint metadata and required workspace-review state |
| `sessions.checkpoints.review.acknowledge` | `{"session_id": string, "checkpoint_id": string}` | Persisted post-restore workspace-review acknowledgement and updated recovery actions |
| `sessions.close` | `{"session_id": string}` | `null` |
| `sessions.recovery.get` | `{"session_id": string}` | Metadata-only session and recovery snapshot |
| `operations.submit` | `{"session_id": string, "idempotency_key": string, "prompt": string, "retry_of_operation_id"?: string}` | Accepted operation snapshot |
| `operations.get` | `{"operation_id": string}` | Authoritative operation snapshot |
| `operations.cancel` | `{"operation_id": string}` | Current operation snapshot (may be `cancelling`) |
| `operations.reconcile` | `{"operation_id": string}` | Reconciled operation snapshot |
| `operations.events.subscribe` | `{"operation_id": string, "after_sequence"?: number}` | Subscription ID and cursor |
| `operations.events.unsubscribe` | `{"subscription_id": string}` | `null` |
| `approvals.list_pending` | `{"operation_id": string}` | Array of pending approval snapshots |
| `approvals.respond` | `{"approval_id": string, "operation_id": string, "decision": "approve"|"reject"}` | `null` |
| `planning.get` | `{"session_id": string}` | Durable workflow and plan snapshot; either section may be absent |
| `planning.recommendation.decide` | `{"session_id": string, "recommendation_id": string, "expected_workflow_revision": integer, "action": "accept"|"reject"|"suggest_changes", "feedback"?: string}` | Updated planning snapshot |
| `planning.plan.decide` | `{"session_id": string, "expected_workflow_revision": integer, "expected_plan_revision": integer, "action": "accept"|"reject"|"suggest_changes", "feedback"?: string}` | Updated planning snapshot |
| `planning.plan.amend` | `{"session_id": string, "expected_plan_revision": integer, "amendment": PlanAmendmentInput}` | Updated planning snapshot |
| `planning.plan.status.set` | `{"session_id": string, "expected_plan_revision": integer, "status": "active"|"paused"|"cancelled"}` | Updated planning snapshot |
| `models.get` | `{}` | Configured model and safe provider availability snapshot |
| `models.select` | `{"provider": string, "base_url"?: string, "model": string}` | Updated configured model and availability snapshot |
| `usage.report.get` | `{"from"?: timestamp, "until"?: timestamp, "provider"?: string, "model"?: string, "session_id"?: string, "task_id"?: string}` | Bounded usage summary and provider/model/session/task/day aggregates |
| `usage.export.csv` | Same usage filter fields | Bounded CSV content, suggested filename and record count; no filesystem path |

### Session recovery frontier and choices

The `sessions.recovery.get` result and the recovery portion of `sessions.resume`
are metadata-only views. They may include `available_actions` and a
`frontier` when the durable Agentic snapshot is available. The frontier
contains the append-only journal cursor, safe session state and run ID,
pending-input count, and suspension ID/kind when present. It never contains
transcript messages, queued prompt text, suspension payloads, provider history,
tool arguments or raw tool output.

The Agentic frontier is not a rewindable checkpoint. Its append-only
journal cursor cannot be used as a restore target and the engine reports
`checkpoint_selection_supported: false` for that journal-level operation.
Separately, the session store persists immutable **conversation checkpoints**
after successfully completed turns. These contain a protocol-valid Agentic
history snapshot and the matching visible user/assistant transcript. The
checkpoint APIs below list and restore those saved snapshots without rewinding
or truncating the Agentic journal.

`available_actions` is an advisory, current-state list:
- `resume_session`: call `sessions.resume` to activate/load an inactive or
  not-yet-recovered session.
- `reconcile_operation`: call `operations.reconcile` for the last operation
  when its durable state requires reconciliation.
- `continue_session`: an active, recovered session can accept a new explicit
  prompt with `operations.submit`.
- `wait_for_operation`: an operation is still queued/running/awaiting
  approval/cancelling; refresh `operations.get` and pending approvals.
- `inspect_only`: recovery needs attention; do not submit more work until an
  operator has inspected the unknown effects and the engine can safely recover.

These actions are not durable grants or checkpoint tokens. The engine rechecks
the session and operation state on every request; stale actions can return
`conflict` or `failed_precondition`. A `recovered` result may still list
uncertain tool names: their outcomes were recorded as unknown and they were
not replayed. The desktop must show the warning and let the user inspect those
effects before choosing to continue. If reconciliation cannot establish a safe
frontier, the session remains blocked for inspection.

### Conversation checkpoint listing and restore

`sessions.checkpoints.list` returns up to 50 most recent immutable snapshots
for the specified logical session. The response contains only safe metadata:
checkpoint ID, owning session ID, operation ID, creation time, journal cursor
and message counts. It never returns serialized Agentic history or prompt/
response payloads.

`sessions.checkpoints.restore` requires the owning session ID, a checkpoint
ID returned by the list API, and the expected latest operation ID (or an empty
string when the session has no operation). The engine rechecks both ownership
and the expected operation under its session mutation guard and rejects stale
requests or sessions with active operations. A successful restore creates a
new conversation-generation ID and appends a restore marker to the session
journal; the prior generation, operation journal and checkpoints remain
available. Any interrupted operation is marked interrupted/recovered without
replaying its prompt or tools.

A conversation checkpoint is **not a workspace checkpoint**. Restoring it does
not revert project files, Git changes, shell commands, databases, remote
services or other external effects. The engine returns
`requires_review: true` and exposes only `inspect_only` until
`sessions.checkpoints.review.acknowledge` durably records the user's explicit
review of current workspace/external state. New prompt submission is rejected
until that acknowledgement is present. The acknowledgement is tied to both the
selected checkpoint and the operation that was latest when the fork was made;
a later operation makes the prior acknowledgement irrelevant.

Checkpoint creation is best-effort after a successfully completed operation.
An operation may succeed without producing a checkpoint if the Agentic session
is not at a settled idle boundary or the snapshot cannot be safely persisted;
the operation result carries a warning in that case. Checkpoint snapshots are
bounded and stored in private engine-owned files. Never expose their payloads
through the sidecar or renderer.

The planning snapshot contains a session-scoped durable `workflow` and/or
`plan`. Workflow data includes stage, revision, recommendations, decision
history and final-plan feedback. Plan data includes task descriptions,
acceptance criteria, dependency IDs, task state, design decisions and
revisioned amendment history. Missing workflow/plan records are represented by
omitting the corresponding snapshot field; a missing session returns
`not_found`.

Every planning mutation must include the revision(s) from the snapshot it is
acting on. Recommendation decisions require `expected_workflow_revision`;
final-plan decisions require both workflow and plan revisions; amendments and
status transitions require `expected_plan_revision`. The store compares these
values under its mutation lock before writing. A mismatch returns `conflict`
without changing durable state; the host must call `planning.get` and present
the refreshed state rather than retrying the old decision blindly.

Every mutation response includes the resulting authoritative snapshot and its
new revisions. After reconnect, event loss, or any uncertain command outcome,
the host must call `planning.get` to reconstruct the durable workflow and plan.
The host should not infer success from a local optimistic state change.

Recommendation decisions apply only to a pending recommendation during the
recommendation stage. The final-plan decision is a separate approval gate and
applies only while the workflow and plan agree that the plan is awaiting
approval. `suggest_changes` requires non-empty feedback. The engine persists
each decision; the renderer must not simulate a decision by appending chat
text.

`planning.plan.amend` accepts an amendment reason and summary plus optional
title/objective changes, added tasks, targeted task updates, and task removals.
The engine validates the complete amendment and persists it as one new plan
revision with before/after audit snapshots. Completed tasks remain immutable;
structural changes to an in-progress task require checkpoint notes. Plan
pause/resume/cancel transitions are validated by the session store and are
rejected while the session has an active operation. Recommendation and
final-plan decisions remain available while the agent is waiting at their
respective explicit user-decision gates.

### Usage reports and CSV export

The `usage.report.get` and `usage.export.csv` methods use the existing
`Runtime.CostService`, usage repository and request-level pricing snapshots.
They do not create another database or pricing calculator. Both methods flush
queued asynchronous usage records before querying so the report/export includes
records accepted before the flush barrier.

The filter fields are optional. When both `from` and `until` are omitted,
the engine defaults to the most recent 30 days. When either date is supplied,
both are required. `from` is inclusive and `until` is exclusive. The maximum
range is 366 days. Provider, model, session and plan-task filters are applied
consistently to the summary and all aggregate dimensions. A session ID must be
a valid logical session ID.

A report includes request success/failure, input/output/cached/cache-write/
reasoning/total token counts, cache hit rate, cost, cache economics, pricing
status counts, tracked-task counts and average task cost. It exposes the
existing provider, model, session, task and day aggregates. Cache savings are
calculated only for records whose stored pricing snapshot supports the
calculation. Unknown pricing and unavailable usage remain separate from a
known zero-cost local/no-charge request.

Report and export queries are capped at 10,000 request records. A query that
would exceed the limit fails with `failed_precondition` and asks the host to
narrow its date range or filters; partial totals are never returned as if they
were complete. Provider/model/session/task dimensions return at most 100 entries each; the
day dimension returns at most 366 entries. Every dimension includes a
dimension-specific `*_truncated` flag when additional groups exist. Aggregate
labels are bounded before crossing the sidecar boundary.

CSV export includes request metadata only: timestamp, provider/model, session/
task/run IDs, attempt, token counts, price/currency/status/version, stored
rate snapshots, cache input economics, success, error type and duration.
Prompt text, assistant responses, raw tool content/arguments, credentials and
raw error messages are not part of the usage record or CSV schema. Text cells
that could be interpreted as spreadsheet formulas are prefixed to neutralize
them when the CSV is opened in spreadsheet software. CSV output
is limited to 10,000 rows and 128 KiB so the complete result fits within the
sidecar's 1 MiB protocol frame limit. The export result contains a suggested
filename, MIME type, CSV content, record count, byte count and generation
timestamp. It never contains a path or accepts a destination path.

The desktop host must use a native save dialog and a narrow privileged native
write command to persist the returned content to the user's chosen location.
React must not receive arbitrary filesystem access or choose a filesystem
path for the engine to write. The engine's suggested filename is metadata only;
the native dialog owns the final destination.

If usage storage failed to initialize or cannot be queried, the engine returns
`unavailable`. It must never represent unavailable storage as an empty report
or zero spend. Invalid filters return `invalid_argument`; oversized query or
export results return `failed_precondition`.

### Provider and model selection

`models.get` returns the configured provider, model, sanitized endpoint,
whether a credential is configured, and provider availability. Provider
availability contains only safe status, bounded model IDs and actionable
messages. It never returns an API key, secret value, environment-variable
contents, raw provider response, or URL user-info/query/fragment.

Discovery is performed only for providers with a supported model-list
contract: LM Studio, Ollama and OpenAI. A custom `openai_compatible` endpoint
is reported with discovery unsupported; its currently configured model may
be shown, but the engine does not assume every compatible endpoint implements
the same discovery behavior.

`models.select` validates the provider, model ID and HTTP(S) endpoint and
runs provider preflight before replacing the runtime agent. A custom
OpenAI-compatible endpoint must provide an explicit base URL. Credentials
remain configured through the existing engine configuration and environment
variable references; they are never accepted in the RPC request or returned
to the host. When the provider or endpoint changes, credentials associated
with the previous endpoint are cleared rather than forwarded to the new host.

Selection is serialized with session activation and operation submission.
It returns `conflict` while any operation is unresolved or any approval is
pending. Provider preflight errors distinguish invalid model configuration,
missing/invalid credentials, unavailable endpoints and models not reported
by the provider. Configuration is persisted atomically with owner-only file
permissions before the active runtime switches to the prepared agent. The
active session's model metadata is appended as a new session record; historical
transcript and execution records are not rewritten.

All parameter objects reject unknown fields. IDs, idempotency keys, prompt
lengths, plan sizes and enum values are validated at the boundary and again by
the engine service/store. Empty methods use an empty object, not `null`.

The host should request the capabilities it implements and treat only the
capabilities returned by initialization as available. An older peer may omit
new optional capabilities; a capability marked required by the host causes
initialization to fail if it is unavailable.

### Retrying a failed chat turn

A host may include `retry_of_operation_id` in `operations.submit` only when
retrying the most recent failed operation for the same session. The referenced
operation must have state `failed` and its safe failure snapshot must set
`retryable: true`. The submitted prompt must exactly match the visible user
prompt recorded for that failed turn. The engine revalidates the source
operation, session, prompt and current session state before accepting the retry.

A retry uses a new idempotency key and creates a new operation ID linked to the
failed attempt. It does not append another visible user transcript entry; the
existing user message is retained and the successful retry may append its
assistant response. This keeps the conversation to one user turn instead of
duplicating the prompt. If the original operation is not the latest failure,
was not marked retryable, or the prompt does not match, the request fails with
`failed_precondition`. A retry must never be used to replay interrupted or
needs-reconciliation operations; those continue through the explicit recovery
and reconciliation flow.

The host should preserve the original failed turn in the UI, clear partial
assistant output from that failed attempt, and attach the new operation stream
to the same visible turn. It must not add a second optimistic user message.

### Operation response shape

Operation snapshots use explicit snake-case wire DTOs; do not serialize Go
struct field names or durable journal representations directly. The stable
fields are `event_cursor`, `id`, `session_id`, `kind`, `state`,
`submitted_at`, `started_at`, `updated_at`, `finished_at`, and optional
`result`, `failure`, and `reconciliation` objects. Failure payloads expose
only the engine error code, safe message and retryability; local error causes
are never serialized.

Session, transcript, recovery, approval and event DTOs use their documented
snake-case JSON fields in `internal/engine/types.go`. Transcript content is
returned only by the explicit `sessions.resume` method; list and recovery
snapshots remain metadata-only.

### Event subscription and multiplexing

A successful `operations.events.subscribe` response returns an opaque
`subscription_id`, the `operation_id` and the accepted `after_sequence`.
The engine then emits event envelopes independently of request responses:

```json
{
  "protocol": "coder.engine",
  "version": {"major": 1, "minor": 0},
  "type": "event",
  "name": "operation.event",
  "sequence": 12,
  "payload": {
    "subscription_id": "sub-opaque-id",
    "event": {
      "event_id": "evt-opaque-id",
      "sequence": 4,
      "operation_id": "op-opaque-id",
      "session_id": "session-opaque-id",
      "type": "assistant.delta",
      "text": {"channel": "assistant", "text": "Hello"}
    }
  }
}
```

The envelope sequence is monotonically increasing for the whole process and
is assigned while holding the serialized stdout writer lock. The nested
engine-event sequence is scoped to its operation and is the resume cursor.
The host correlates events using both `subscription_id` and `operation_id`.

Text-bearing events use the nested event's `type` and `text.channel` together:
`narration.delta` / `narration` carries a transient, user-visible working
update flushed before a tool call; `assistant.delta` / `assistant` carries
the completed user-facing response; and `thinking.delta` / `thinking`
remains the provider thinking preview. Narration is not transcript data.

The server emits `operation.stream.closed` with the subscription ID,
operation ID and a bounded reason when a subscription ends naturally or due
to overflow. The host can cancel a live subscription with
`operations.events.unsubscribe`. Closing stdin, shutdown or process exit
cancels all subscriptions.

An engine `stream.overflow` event or an expired cursor is not permission to
resubmit the prompt. The host must fetch `operations.get` and
`sessions.recovery.get` as needed, then subscribe again from the authoritative
operation cursor. A subscribe request whose cursor has expired fails with the
stable `cursor_expired` error code.

Requests and events may be interleaved on stdout. The server supports a
bounded number of in-flight requests (maximum 16); once that limit is reached,
the bounded inbound queue and stdio pipe apply backpressure until a handler
finishes. The server supports at most 8 operation subscriptions; exceeding
that subscription limit returns a retryable `resource_exhausted` error.
Every response retains its request ID. A single serialized writer orders
responses and events and enforces the 1 MiB frame limit. The host must
multiplex by request ID; it must not hold a global request lock while waiting
for a long-lived event stream.

### Error mapping

Engine `ServiceError` values map to their stable engine error code, safe
message and retryability. Local causes and stack traces are omitted. Invalid
wire parameters return `invalid_argument`; unsupported methods return
`method_not_found`; unexpected internal failures return a generic
`internal` message without leaking local diagnostics. A `cursor_expired`
error tells the host to refresh snapshots rather than replay the prompt.

## NDJSON framing and failure behavior

- Each frame is one UTF-8 JSON object followed by exactly one LF byte.
- CRLF input is accepted as JSON whitespace before LF.
- A UTF-8 BOM, blank line, malformed JSON, invalid envelope, unknown message
  type, unknown envelope field, or unsupported version is rejected.
- A frame may contain at most 1 MiB before LF. The limit applies to encoded
  bytes, not decoded character count.
- A stream ending with a non-empty partial frame before LF is a truncated-frame
  error, not a complete message.
- An oversized frame is discarded through its next LF before the decoder
  reports the size error, allowing a subsequent read to resume at the next
  frame. If EOF occurs first, the oversized-frame error is still returned.
- Each frame is validated independently. A malformed frame is a protocol
  failure; the host should terminate the sidecar rather than guess request state.

The Go DTO package and Rust Tauri host adapter enforce envelope types,
required fields, version checks, payload shape, IDs, event sequences and frame
limits before sending or consuming messages. The Go protocol package has no
runtime, terminal UI or network dependencies.

## Conformance fixtures and fuzzing

The cross-language lifecycle contract is represented by newline-delimited
fixtures in:

- Go: `internal/protocol/testdata/contract.ndjson`
- Rust: `LightenSoft/Coder-IDE/desktop/src-tauri/protocol-testdata/contract.ndjson`

These files must remain byte-for-byte identical. Both protocol test suites
decode every fixture and assert the same request, response, error and event
envelope counts. Add a fixture to both copies whenever a wire-compatible
contract case is introduced.

The Go package includes native Go fuzz targets. Run them from the Go
repository root:

```sh
go test ./internal/protocol
go test -fuzz=FuzzDecodeMessage -fuzztime=30s ./internal/protocol
go test -fuzz=FuzzReadMessageFrames -fuzztime=30s ./internal/protocol
```

The Rust host includes deterministic malformed-input corpus tests in
`cargo test` and separate coverage-guided targets under
`Coder-IDE/desktop/src-tauri/fuzz`. With `cargo-fuzz` and Rust nightly
installed, run them from the Tauri crate directory:

```sh
cargo +nightly fuzz run protocol_decode -- -max_len=1048576 -timeout=5
cargo +nightly fuzz run protocol_framing -- -max_len=2097154 -timeout=5
```

Fuzz targets cap input length; the framing targets cap the number of frames
read per input. Do not remove those caps or use unbounded stream readers.
