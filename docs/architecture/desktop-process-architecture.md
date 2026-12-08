# Desktop Process Architecture

## Status

**Proposed** based on the approved Tauri 2/Rust desktop direction and the verified current Go composition. No desktop project or Go sidecar exists in the audited source snapshot.

## Process model

- One Tauri desktop process owns the main window and Rust native services.
- A managed Go sidecar owns agent runtime/domain services for the desktop session.
- Child processes for interactive shells (PTY), language servers and debug adapters are managed as explicit child processes by the native service layer (or by a deliberately chosen Go service where a reuse case is stronger).
- React is an unprivileged presentation layer; it calls narrow Tauri commands/events, not arbitrary OS process APIs.

Tauri supports bundling external binaries as sidecars via `bundle.externalBin`; its shell plugin requires an explicit `shell:allow-spawn`/`allow-execute` capability for the selected sidecar. See [Tauri sidecars](https://v2.tauri.app/develop/sidecar/) and [shell plugin sidecar API](https://v2.tauri.app/reference/javascript/shell/).

## Go sidecar responsibilities

Reuse existing packages for:

- Agent construction, streaming, cancellation and recovery.
- Provider/model configuration and requests.
- Tool registration/execution and deterministic permission policy.
- Plan/recommendation workflow.
- Approval broker and activity event generation.
- Session transcript and durable Agentic journal.
- Usage capture, SQLite persistence, pricing and reports.
- Existing optional observability.

Do not place a duplicate planning model, approval store or cost calculator in Rust/React. The Go engine is the business-state authority.

## Rust native-service responsibilities

- Spawn only the bundled engine path or a validated development binary; never accept arbitrary executable paths from renderer input.
- Establish IPC streams and serialize writes through a single writer.
- Capture stderr separately from the protocol stdout.
- Watch process exit, distinguish graceful shutdown from crash, and provide restart/recovery affordances.
- Manage interactive PTYs: create, write, resize, signal/terminate, detach and list sessions.
- Provide native folder/file dialogs and scoped filesystem/file-watch functions.
- Manage language server/debug adapter process lifecycles with protocol-aware readers/writers.
- Clean up child process trees on application exit, with platform-specific handling.

## Startup sequence

1. Tauri initializes a minimal capability set and opens the app shell.
2. Rust resolves app data/config locations and verifies the engine binary's expected version/path.
3. Rust starts the sidecar with a clean working directory/environment policy.
4. A protocol handshake exchanges protocol version, engine version, supported capabilities and a fresh process instance ID.
5. Desktop requests workspace/session metadata and current durable operation state.
6. UI renders disconnected/starting/recovery states until the handshake and reconciliation complete.
7. Only then enable agent submission and approval controls.

The engine should not initialize interactive TUI state in desktop mode. Introduce a separate headless composition root rather than trying to emulate a terminal or relying on TTY detection.

## Shutdown and restart

1. UI requests graceful app/engine shutdown.
2. Engine stops accepting new runs, cancels or pauses operations according to explicit policy, persists state and flushes usage/telemetry.
3. Rust awaits bounded process exit.
4. PTYs and auxiliary children are handled according to user session-persistence policy; do not kill a user terminal silently without a clear product rule.
5. If the engine does not exit, expose a force-quit path and record that shutdown was unclean.

On crash, do not replay the last prompt/tool call. Re-launch and query the durable harness journal; reconcile uncertain tools using the existing unknown-outcome semantics.

## Instance model — recommended MVP decision

Run **one Go engine sidecar per open workspace context**, supervised by the Tauri host. A desktop window opens one workspace and owns one engine process; additional workspace windows/contexts get their own engine process. The Go process receives one explicit workspace root at startup and owns that workspace's `workspace.Workspace`, session store, planning state, approval broker, activity stream and tool registry.

This is the safest initial fit for the verified code: `internal/app.Run` resolves one workspace root and creates one workspace-scoped session store, while `agent.Engine` is constructed with one workspace, broker pair and store. The tool registry also captures the workspace object. A singleton multi-workspace engine would require a larger refactor to thread workspace/session context through every operation and prove isolation across concurrent runs. Do not build that complexity into the first sidecar.

The Tauri host remains one desktop application process and may supervise multiple engine children, one per open workspace. Shared user preferences and credential access belong in the host; session and planning data remain workspace-scoped in Go. Usage database placement and concurrent writer behaviour must be settled in the sidecar spike before finalizing per-process database ownership.

This is a **recommendation**, not an accepted implementation decision. Validate with a process-lifecycle spike: open two workspace windows, run independent sessions, close/reopen one window, and verify there is no cross-workspace tool/session leakage. See ADR-004.

## Bundling and updates

Build `coder-engine` per target triple and package it using Tauri `externalBin`. Sign the desktop app and sidecar together where platform policy requires it. Installer/update manifests must keep the UI and engine protocol versions compatible. Ship protocol compatibility metadata and reject unsupported major versions with actionable error.
