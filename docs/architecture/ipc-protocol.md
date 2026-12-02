# Desktop ↔ Go Engine IPC Protocol

## Status

**Proposed draft — not implemented or accepted.** This protocol is designed around a single local Go child process, a trusted Rust supervisor and an untrusted renderer. Confirm framing and backpressure in a spike before freezing the contract.

## Transport recommendation

Start with JSON-RPC 2.0 over newline-delimited JSON (NDJSON) on the Go process's stdin/stdout:

- stdin: requests from Rust to Go.
- stdout: responses and notifications from Go to Rust.
- stderr: diagnostics/logs only; never parse diagnostics as protocol.
- One serialized writer per stream; concurrent goroutines must not interleave JSON lines.
- UTF-8 JSON object per line; reject malformed, oversized and partial messages at EOF.

Rationale: local parent/child communication avoids a listening port, authentication/token and network discovery lifecycle. JSON-RPC already supplies request IDs, notifications and error envelopes. Use one process for a desktop instance initially. Revisit transport if multi-client/remote engine support becomes a real requirement.

**Limits to settle in prototype:** maximum message bytes, stream chunk bytes, event queue bounds, JSON decoder strategy, stdout buffering and shutdown behavior. Never buffer an unbounded assistant stream or terminal output.

## Envelope shapes

Request:

```json
{
  "jsonrpc": "2.0",
  "id": "req-uuid",
  "method": "agent.submit",
  "params": {
    "protocol_version": 1,
    "session_id": "session-id",
    "message": "Inspect the project"
  }
}
```

Response:

```json
{
  "jsonrpc": "2.0",
  "id": "req-uuid",
  "result": {
    "operation_id": "run-id",
    "accepted": true
  }
}
```

Notification:

```json
{
  "jsonrpc": "2.0",
  "method": "agent.event",
  "params": {
    "protocol_version": 1,
    "session_id": "session-id",
    "operation_id": "run-id",
    "sequence": 12,
    "type": "tool.started",
    "payload": {}
  }
}
```

Error response uses JSON-RPC `error` with stable Coder error `code`, safe `message`, and optional structured `data`. Do not return stack traces, secrets or raw provider payloads to the UI.

## Handshake

First request: `system.hello` with supported protocol major/minor range and requested capabilities. Response includes:

- `protocol_version` and `protocol_min_version`/`protocol_max_version` (or explicit supported list).
- `engine_version` and build ID.
- `process_instance_id` (new on every process start).
- capabilities (method/event names and optional feature flags).
- platform/architecture identifier.

If no overlapping protocol major exists, stop the engine and show an upgrade/mismatch message. Do not silently downgrade semantics.

## Proposed method groups

| Method | Direction | Purpose |
|---|---|---|
| `system.hello` | UI→engine | Negotiate protocol and capabilities |
| `system.ping` | UI→engine | Liveness check |
| `system.shutdown` | UI→engine | Bounded graceful shutdown |
| `workspace.open` | UI→engine | Register/activate workspace context |
| `workspace.close` | UI→engine | Close workspace context safely |
| `workspace.get_state` | UI→engine | Resolve current workspace/session metadata |
| `session.list` | UI→engine | List persisted sessions |
| `session.create` | UI→engine | Create a logical session |
| `session.resume` | UI→engine | Resume a persisted session and return authoritative snapshot |
| `session.close` | UI→engine | Close in-memory harness session without deleting durable journal |
| `agent.submit` | UI→engine | Start one prompt/turn; returns operation ID |
| `agent.cancel` | UI→engine | Request cancellation of an operation |
| `agent.get_operation` | UI→engine | Reconcile status after reconnect/crash |
| `approval.respond` | UI→engine | Accept/reject a currently pending approval ID |
| `planning.start` | UI→engine | Start planning workflow |
| `planning.decide_recommendation` | UI→engine | Submit accept/reject/revision feedback |
| `planning.decide_plan` | UI→engine | Approve/reject final plan |
| `activity.list` | UI→engine | Read a bounded activity snapshot |
| `cost.query` | UI→engine | Query usage/cost summaries |
| `provider.list` / `provider.select` | UI→engine | List/select model providers/models where supported |

These are proposed service methods, not functions currently present in the repository. Do not expose Go package internals as RPC names.

## Proposed event groups

Every operation event includes session ID, operation/run ID, monotonically increasing per-operation sequence and process instance ID. Suggested event types:

- `agent.started`, `assistant.delta`, `assistant.completed`.
- `tool.started`, `tool.output`, `tool.completed`, `tool.failed`.
- `approval.requested`, `approval.resolved`, `approval.expired`.
- `planning.changed`, `plan.changed`.
- `activity.changed`, `usage.recorded`.
- `agent.completed`, `agent.failed`, `agent.cancelled`, `session.recovery_required`.

Do not emit provider private reasoning as a default event. The current TUI can display some transient provider thinking, but desktop protocol should explicitly decide whether to support it; it must not be persisted as user-visible transcript or exported via telemetry.

## Approval contract

Pending approval snapshot/event must carry a server-generated `approval_id`, `session_id`, `operation_id`, `tool_call_id`, `tool_name`, structured arguments, risk level/reason and creation time. `approval.respond` returns accepted/rejected/expired/already-resolved. The Go engine verifies the ID against its currently pending broker request and one-shot reply. Renderer-side state never authorizes execution.

The current `approval.Broker` is channel-based and process-local; approval state is not independently durable. Reconnect must query current pending broker requests (requires a new service-facing registry) rather than assume the old UI modal remains valid.

## Cancellation and ordering

- Each long-running action returns an operation ID.
- `agent.cancel` is idempotent for a known active operation and reports terminal/already-finished for inactive IDs.
- Notifications are sequenced; if a sequence gap occurs, call `agent.get_operation`/snapshot to recover rather than guessing lost output.
- Cancellation acknowledgement is not proof that a child OS process has exited. Tool handler/process cleanup must be observed.
- Operation IDs must be idempotency keys for submission/reconciliation. If the UI loses a response to `agent.submit`, it must query or retry with the same client-generated idempotency key; never create an accidental duplicate run.

## Recovery

On startup/reconnect, UI sends last known process instance ID and last per-operation sequence. If process instance differs, engine returns authoritative session/run snapshots. Durable Agentic journal state decides continuation. A started tool without durable completion has unknown outcome and must not be automatically re-executed.

## Protocol security

The renderer cannot open arbitrary IPC files/pipes or choose executable arguments. Rust validates payload sizes and allowed methods; Go validates every method's params, workspace and permission requirements. Keep secrets out of protocol events and error text. Protocol data is untrusted even when passed locally.

## Related protocols

Do not reuse Coder NDJSON framing for LSP or DAP. Both have their own stream framing and lifecycle. A future Rust protocol bridge must parse/serialize each protocol correctly.
