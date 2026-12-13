# Engine event DTOs

This document defines how the Go runtime projects Agentic execution, tool activity and durable planning notifications into renderer-independent `engine.Event` values. It describes the application event stream; the NDJSON envelope has its own transport-wide event sequence.

## Identity, ordering and timestamps

Every event emitted by an accepted operation is assigned its `OperationID`, `SessionID`, UTC `OccurredAt`, monotonically increasing per-operation `Sequence`, and stable `EventID` (`operation_id:sequence`). The sidecar transport adds its own process-wide envelope sequence when it writes an event frame. Consumers should use `EventID` for deduplication and `Sequence` for resuming the operation stream.

The operation manager serializes all mapped event sources through one publish path. Agentic stream order is preserved; activity and plan channels preserve their own source order. Events from independent sources are ordered by the order in which the adapter receives them. A plan event is a notification, not a snapshot: the adapter reloads the current plan and planning workflow from the session store because their notification channel intentionally coalesces rapid updates.

Operation terminal events (`operation.completed`, `operation.failed`, `operation.cancelled`) remain authoritative. `execution.progress` reports an Agentic completion/failure milestone but does not replace the operation's terminal snapshot.

## Wire-shape smoke test

The JSON envelope for an engine event and its operation snapshot payload use snake-case field names (`event_id`, `operation_id`, `session_id`, `occurred_at` and the one selected payload field). The operation manager supplies event identity and correlation metadata; adapters should not construct these values themselves.

## Event mapping

| Source / current TUI behavior | Engine event / DTO | Notes |
| --- | --- | --- |
| Agentic assistant text before a tool call | `narration.delta` / `TextDelta` | User-visible working update; one event per narration round, not durable transcript data |
| Agentic assistant text remaining after a successful run | `assistant.delta` / `TextDelta` | Final user-facing assistant response; persisted in the visible transcript |
| Agentic thinking delta | `thinking.delta` / `TextDelta` | Provider thinking metadata/preview; transient and not part of the visible transcript |
| Agentic tool-call preview | `tool.activity` / `ToolActivity(planned)` | Includes call ID and name only; raw arguments are not forwarded |
| Activity instrumentation tool start | `tool.activity` / `ToolActivity(started)` | Includes attempt and redacted argument preview |
| Activity command output chunks | Coalesced into final `tool.activity(execution_finished)` | Raw chunks are not forwarded to the sidecar because secret values can span chunk boundaries. The existing TUI continues receiving its live local chunk stream |
| Activity command execution result | `tool.activity(execution_finished)` | Carries redacted output preview, output byte count, truncation flag, success and sanitized error |
| Agentic committed tool result | `tool.result_committed` / `ToolActivity(result_committed)` | Carries a redacted, bounded result preview and byte/truncation metadata |
| Activity tool handler completion/failure/suspension | `tool.activity` / corresponding terminal `ToolActivity` state | Distinguishes handler completion from process execution completion |
| Durable plan or planning workflow notification | `plan.updated` / `PlanUpdate` | Contains the latest available plan and workflow revisions/status; clients reload detailed plan data through the session API |
| Agentic stream done/error | `execution.progress` | Milestone only; operation state remains authoritative |
| Activity observer overflow | `observation.gap` | Activity telemetry for that operation is incomplete; this telemetry is not durably retained |
| Operation event subscriber overflow | `stream.overflow` | Subscriber channel closes; refresh operation state and resume from its current cursor |

Assistant text deltas are buffered until a boundary is known. Text accumulated before a tool-call start is emitted as one `narration.delta`; the buffer resets so a later narration round is a separate event. Text remaining when a stream completes successfully is emitted as `assistant.delta` and is the only streamed text persisted as the completed assistant transcript. Partial text from a failed or cancelled run is emitted as narration, never as a completed assistant answer.

Unknown Agentic stream event types are ignored. Raw streamed tool-argument fragments are intentionally not exposed; the admitted tool-start event provides a redacted argument preview instead.

## Bounded output and privacy

Tool output previews crossing the engine event boundary are redacted and capped at 16 KiB per event. `OutputBytes` is the size of the complete redacted text before preview truncation; `OutputTruncated` explicitly reports that the preview is incomplete. Structured tool results use the existing activity formatter, which redacts common sensitive fields and applies its own 6,000-rune preview cap.

There is no durable output-artifact retrieval endpoint in this phase. A truncated event is a preview, not an implicit promise that the original output can be fetched later. Activity notifications are transient telemetry and are not written to the durable session journal. If the observer queue emits `observation.gap`, consumers must treat that operation's activity history as incomplete.

## Agent Tasks and Agent Runs

A durable operation is the Go-owned Agent Task record: its accepted prompt is
not exposed by task-list snapshots, and its persisted lifecycle remains
authoritative across desktop reconnects. The host lists recent tasks through
`operations.list`, scoped to the active workspace and optionally a session;
it inspects/cancels them through the existing operation APIs.

An Agent Run is a `run_command` tool invocation inside an operation. Its
`call_id`, attempt, lifecycle and bounded output preview are correlated to the
owning `operation_id` and `session_id`. Runs do not create a second process
execution path: command policy and approvals remain in the Go tool registry.
Interactive user shells remain Rust-owned PTYs and are not an Agent execution
channel.

## Explicit non-goals

- Approval request/response state remains on the existing approval broker and is implemented in P3-07 (#42); the current TUI approval pane is not driven by Agentic text or tool activity events.
- Terminal-only state such as scroll positions, viewport batching, command-pane dismissal, local elapsed-time ticks and key handling is not an engine event.
- Provider-specific thinking signatures and opaque tool argument deltas are not forwarded as renderer-facing DTOs.
- This phase does not add a durable tool-output archive or output retrieval API.
- The existing TUI continues consuming its current StreamResult, activity broker and plan-event subscriptions; no React or terminal presentation type is imported by the engine contract.
