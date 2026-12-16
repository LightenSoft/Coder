# Coder IDE — Roadmap

## Product objective

Deliver a cross-platform desktop IDE with a first-class AI coding agent, code editor, integrated terminal, source control, language intelligence and debugging. Preserve the existing Go CLI and agent capabilities; introduce desktop services through explicit contracts instead of moving agent business logic into the UI or Rust layer.

## Phase sequence

| Phase | Name | Objective | Exit gate |
|---|---|---|---|
| 0 | Architecture Audit and Project Baseline | Verify the current codebase, establish tracking, document boundaries and produce a dependency-ordered backlog. | Owner reviews the source audit, open decisions, platform risks and Phase 1 plan. |
| 1 | Desktop Foundation | Create a Tauri 2 + React/TypeScript shell, theme system, layout, navigation, command palette, settings and keyboard routing. | Signed-off macOS/Windows/Linux development builds launch; panel layout and accessibility basics work; no agent backend is required yet. |
| 2 | Workspace and Editor | Add workspace open/close, file explorer, safe file operations, Monaco tabs/splits, save/dirty state, search and external file-change reconciliation. | A user can open and edit a real project; unsaved buffers are never silently overwritten. |
| 3 | Go Engine Integration | Extract a headless engine entry point around existing Go packages, add versioned IPC, process supervision, event streaming, cancellation and session recovery. | Desktop and CLI share agent domain services; protocol tests and crash/recovery tests pass; existing CLI remains usable. |
| 4 | Agent Experience | Integrate conversation, plan proposals/decisions/amendments, tool activity, contextual approval, execution output, sessions and cost explorer. | Existing TUI agent workflows can be completed graphically with backend-validated approvals and recovery. |
| 5 | Terminal and Git | Add persistent interactive PTYs, multi-terminal tabs, shell discovery, Git status/diffs/stage/commit/branch/history. | Terminal sessions survive panel changes and attach/detach; Git workflows work without bypassing Coder agent permissions. |
| 6 | LSP and Debugging | Add process-managed language servers and DAP adapters, diagnostics, completion, navigation, breakpoints, stepping, variables and watches. | Go and Python are validated first; TypeScript/JavaScript and Kotlin are added after their adapter/runtime constraints pass acceptance tests. |
| 7 | Production Readiness | Harden OS integration, packaging, signing, updates, crash reporting, performance, security and release automation. | Fresh install and end-to-end scenarios pass on supported macOS, Windows and Linux versions. |

## Cross-phase invariants

- The Go agent engine remains independent of React and Tauri.
- The existing `coder` CLI remains supported.
- Agent tool authorization remains in the Go permission/approval path; the UI cannot self-authorize.
- The user terminal is a separate interactive PTY experience, not a shortcut around agent command safety.
- The durable Agentic journal remains authoritative for recovering in-flight agent work.
- No tool call with an uncertain outcome is replayed automatically.
- Open editor buffers are reconciled with external and agent file writes without discarding user edits.
- Platform-specific process and shell behaviour is isolated behind tested adapters.

## Dependencies

- Phase 1 precedes all desktop UI feature phases.
- Phase 2 provides the workspace/editor surface needed by Phases 3–6.
- Phase 3 precedes Phase 4; Phase 4 depends on the agent transport and session APIs.
- Phase 5 may begin after Phase 1 but its editor-facing integration depends on Phase 2.
- Phase 6 depends on Phase 2 workspace/document synchronization and Phase 1 process services.
- Phase 7 depends on the functional surface being stable across Phases 1–6.

## Initial Phase 1 task breakdown

See [`PHASE_1_DRAFT_BACKLOG.md`](PHASE_1_DRAFT_BACKLOG.md) for independently scoped draft issues P1-01 through P1-09, dependencies, acceptance criteria, test evidence and risks. These are not yet GitHub issues and must not be started before Phase 0 owner approval.

## Scope discipline

Each GitHub issue must be independently reviewable and include dependencies, acceptance criteria, verification and platform scope. Keep Phase 1–7 work at the right level until Phase 0 decisions are reviewed; do not create implementation details that the audit has not validated.
