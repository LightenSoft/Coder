# ADR-002: Go Engine Sidecar and Local IPC

- **Status:** Proposed
- **Date:** 2026-12-02
- **Decision owners:** Product owner / Coder technical leadership

## Context

The current `cmd/coder` entry point calls `app.Run`, which initializes all agent dependencies and starts Bubble Tea. `internal/agent.Engine` exposes run/recovery/close methods but is not packaged as a standalone service process. A desktop UI requires an independent process contract and lifecycle.

## Proposal

Introduce `cmd/coder-engine` as a headless service composition root around existing Go packages. Keep `cmd/coder` and `app.Run` supported. Rust launches the engine as a managed Tauri sidecar. Start with JSON-RPC 2.0 over newline-delimited JSON over child stdin/stdout. Engine writes protocol only to stdout and logs to stderr. Rust owns one serialized stdin writer and supervises process exit/restart.

## Rationale

- No local listening port or socket authentication required for a single local parent/child relationship.
- JSON-RPC request IDs support concurrent request/response and notifications.
- Go keeps provider, agent, tool safety, plan, session and cost ownership.
- Desktop lifecycle is independent from TUI lifecycle.

## Alternatives

- Local HTTP/WebSocket server: enables multiple clients but adds port selection, authentication, binding, lifecycle and local-network attack surface. Revisit for remote/second-client support.
- In-process cgo/FFI: couples Rust and Go release/lifecycle and increases ABI complexity; not selected for initial design.

## Open design items

- Confirm the recommended one-engine-process-per-open-workspace model with a two-workspace lifecycle/isolation spike.
- How to represent provider model switching and per-workspace config.
- Message size/backpressure, stream chunking and process stderr rotation.
- Request idempotency and lost `agent.submit` response recovery.
- How pending approval IDs are enumerated after reconnect.
- How engine process can preserve/restore TUI-compatible session semantics.

## Consequences

No implementation is authorized by this ADR. Prototype with process/transport tests and obtain owner approval before freezing the protocol. Use separate LSP/DAP framings; they are not Coder NDJSON.

## Validation

Run Go process in a PTY-free mode; handshake; submit prompt; stream tool/model events; request approval; cancel; restart during a run; recover without replaying uncertain tools; verify CLI unchanged.
