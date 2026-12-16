# System Architecture

## Status and scope

- **Verified current implementation:** findings are anchored to live `Ubpat16/Coder` `main` at `f580005a5705ef15cf4b8421d6ce39f3e65a003f`, with the 2026-11-28 ZIP used only where a complete archive inventory or source context is needed. Selective live fetches confirm the current CLI/app/agent/session architecture described here.
- **Approved product direction:** full desktop IDE; macOS, Windows and Linux target; preserve the Go agent and CLI.
- **Proposed architecture:** Tauri 2/Rust desktop host, React/TypeScript frontend, managed Go engine process, typed versioned IPC. Detailed integrations remain proposed until prototype and owner review.

## Current runtime

```mermaid
flowchart TD
  CLI[cmd/coder CLI] --> APP[internal/app.Run]
  APP --> CFG[config + workspace]
  APP --> MODEL[model provider/discovery]
  APP --> STORE[session store + Agentic journal]
  APP --> USAGE[SQLite usage/cost recorder]
  APP --> BROKERS[approval + activity + plan event brokers]
  APP --> AGENT[internal/agent.Engine]
  AGENT --> HARNESS[Agentic durable harness]
  AGENT --> TOOLS[internal/tools.Registry]
  APP --> TUI[Bubble Tea v2 TUI]
  TUI <--> AGENT
  TUI <--> BROKERS
  TUI <--> STORE
```

`cmd/coder` parses flags and calls `app.Run` (`cmd/coder/main.go:14-40`). `app.Run` configures logging/telemetry, loads config and workspace, discovers/selects model, initializes session and cost persistence, creates brokers and the agent, then starts Bubble Tea (`internal/app/app.go:46-235`). The current UI is not a separate process.

## Target desktop runtime (proposed)

```mermaid
flowchart TD
  subgraph Desktop[Coder Desktop]
    UI[React + TypeScript]
    Tauri[Tauri 2 WebView host]
    Rust[Rust native services]
    UI <--> Tauri
    Tauri <--> Rust
  end
  Rust <--> |versioned JSON-RPC over local stdio IPC| Engine[Go coder-engine sidecar]
  Engine --> Domain[Existing Go agent/provider/tool/session/plan/cost packages]
  Rust --> FS[OS filesystem + file watcher]
  Rust --> PTY[PTY processes]
  Rust --> LSP[LSP adapters/processes]
  Rust --> DAP[DAP adapters/processes]
  Rust --> Git[Git CLI]
  Engine --> Providers[Local and remote LLM providers]
```

React owns presentation and transient interaction state. Rust owns the privileged desktop boundary: process supervision, PTY, native dialogs, file watching and OS integration. Go owns agent domain behaviour, policy/approval, planning, sessions, model providers, tool execution and cost capture. Each responsibility must have one authoritative owner.

## Architectural boundaries

| Concern | Owner | Boundary |
|---|---|---|
| Editor rendering, tabs, panels, agent transcript and views | React | Typed UI services and state stores |
| Native window and desktop permissions | Tauri/Rust | Narrow Tauri commands/capabilities |
| Go engine lifecycle | Rust process supervisor | Spawn known sidecar binary; supervise stdin/stdout/stderr/exit |
| Agent run, tool policy, planning, approvals | Go engine | Versioned IPC service interface around existing domain packages |
| Interactive shell | Rust PTY service | Session-scoped PTY API; independent from agent command execution |
| Agent command execution | Go tools + commandsafety | Preserve current approval/policy path |
| Session, durable run journal and plan state | Go session/harness packages | Engine API returns snapshots/events; no duplicate frontend authority |
| Usage/cost records | Go usage/storage/cost | UI queries report DTOs from engine |
| LSP/DAP process orchestration | Rust native services (proposed) | Per-server/per-adapter child process with protocol stream adapters |
| Git desktop operations | Native service adapter (proposed) | Invoke installed Git CLI with explicit args and workspace root |

## Non-negotiable invariants

1. The CLI remains a supported product entry point.
2. Go packages do not import Tauri or React.
3. Rust does not reimplement agent policy, plan semantics or session state.
4. The frontend cannot grant approvals by mutating UI state; the Go engine validates every response against a currently pending action.
5. PTY commands are user-initiated terminal actions, not a way to bypass agent command safety.
6. The Agentic durable execution journal remains authoritative after crashes.
7. File writes notify open editors; user edits are never discarded on external change.
8. Cross-platform support requires shell/process abstractions and per-OS testing, not just a multi-target installer.

## Current gaps to close in later phases

- No `cmd/coder-engine` or headless server entry point exists at the audited live `main` head.
- `internal/app.Run` composes agent and Bubble Tea directly; composition needs a reusable app/service layer.
- Agent engine construction depends on concrete runtime dependencies and the TUI-local interfaces are not yet a public transport-neutral API.
- Command execution is explicitly Bash-based (`/bin/bash -lc`) and README currently lists macOS/Linux with Bash as a requirement.
- There is no Rust/Tauri or frontend project in the audited repository tree at the observed live `main` head.
- LSP, DAP, PTY and Git desktop UI are not implemented in current source.

## Decision status

Tauri 2 + React + TypeScript and Go engine preservation reflect the approved product direction. Sidecar transport, API shapes, LSP bridge, PTY crate and details of Git services are proposals requiring technical spike and ADR review. See `decisions/`.
