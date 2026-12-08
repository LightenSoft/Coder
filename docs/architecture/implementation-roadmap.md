# Implementation Roadmap — Phase 1 to Phase 7

This is a dependency-ordered implementation outline. Create GitHub Issues after owner reviews Phase 0 decisions and estimates. Do not mark recommendations Accepted solely because they appear here.

## Phase 1 — Desktop Foundation

**Goal:** launch a minimal secure desktop shell on all target OSes.

1. Confirm actual repository, CI and target build matrix; create desktop app under `desktop/` without moving Go source.
2. Bootstrap Tauri 2, Rust and React/TypeScript/Vite; establish strict type/lint/build pipeline.
3. Configure least-privilege Tauri capabilities, CSP, navigation restrictions and safe external links.
4. Implement app shell: activity bar, title/workspace header, explorer/editor/agent/bottom-panel placeholders.
5. Implement design tokens, dark/light themes, typography and accessible component primitives.
6. Implement Allotment layouts with persisted panel sizes and robust remount behaviour.
7. Add command palette, platform-aware shortcut registry, focus and modal infrastructure.
8. Add window preferences and settings persistence; do not duplicate Go config ownership prematurely.
9. Build/launch smoke tests on macOS, Windows and Linux; measure basic launch/idle memory.

**Exit:** packaged development builds launch on each target, theme/layout/shortcuts work, strict capability review passes.

## Phase 2 — Workspace and Editor

1. Define workspace identity/URI and open/close/recents contracts.
2. Native folder picker and file watcher service.
3. File explorer tree with lazy loading, filtering, Git status slots and safe file operations.
4. Monaco integration, language modes, theme synchronization and editor options.
5. Tabs, dirty markers, close confirmation, split groups and persisted restore state.
6. Save/save-as/revert, atomic write, encoding/newline/BOM and large-file limits.
7. External change reconciliation with dirty-buffer conflict protection.
8. Workspace search, quick open and navigation.
9. Add unit/integration/e2e tests for large trees, symlinks, rename/atomic replace and unsaved conflicts.

**Exit:** real projects open/edit/save safely and reopen with tabs/layout restored.

## Phase 3 — Go Engine Integration

1. Extract service composition from `internal/app.Run`; preserve current CLI.
2. Define transport-neutral Go `EngineService` interface below TUI and desktop adapters.
3. Introduce `cmd/coder-engine` headless executable with no TTY/Bubble Tea dependencies.
4. Add protocol package, schema validation, version handshake and bounded NDJSON transport.
5. Add operation IDs, idempotent submit/reconciliation, streaming and cancellation.
6. Adapt Agentic stream observations and activity/plan events into serialized DTOs.
7. Bridge approval requests with stable pending IDs and server-side response validation.
8. Integrate session list/create/resume/close and recovery snapshots.
9. Add sidecar build matrix, Tauri spawn capability and process supervision.
10. Contract tests, fuzzed framing tests, process crash/timeout/duplicate-submit tests, CLI regression tests.

**Exit:** graphical app can safely run/stop/resume existing agent sessions while CLI remains intact.

## Phase 4 — Agent Experience

1. Conversation UI and streamed assistant text.
2. Model/provider selection and availability/error states.
3. Plan recommendations, alternatives and decision loop.
4. Final plan review, acceptance/rejection, amendments, pause/resume and progress.
5. Approval queue, risk explanation, JSON details, approve once/reject and pending-state recovery.
6. Tool activity timeline with output/details/elapsed time and execution status.
7. Execution cancellation and terminal output viewer.
8. Session switcher/recovery/checkpoint selection and unknown tool outcome UX.
9. Cost Explorer backed by existing cost service; pricing state, per-provider/model/day/task filters and export.
10. E2E workflows covering full planning/approval/execution/recovery.

**Exit:** all existing TUI workflows have graphical equivalents and backend-enforced semantics.

## Phase 5 — Terminal and Git

1. PTY library/platform spike and shell discovery.
2. Rust terminal manager with input/output/resize/signal/exit events and bounded flow control.
3. xterm.js integration, fit/search/web-links, theme and font settings.
4. Multiple persistent tabs, cwd and environment display, reconnect/detach semantics.
5. Git repo/status/branch and diff surfaces.
6. Stage/unstage/discard/commit with explicit confirmations and safe path scoping.
7. History/branch switching and conflict handling.
8. Test PTY encoding, interactive TUI programs, shell startup files, Windows ConPTY, process-tree cleanup and orphan recovery.

**Exit:** terminal and common Git workflows usable on supported OSes; agent command policy remains separate.

## Phase 6 — LSP and Debugging

1. Monaco language-client/stdio bridge prototype; choose version only after end-to-end spike.
2. Language server registry/install/discovery/configuration UX.
3. Go `gopls` initialization, document sync, diagnostics, completion, hover, definition/references/rename.
4. Python Pyright integration including interpreter/venv resolution.
5. TypeScript language server and workspace package resolution.
6. Kotlin server evaluation and JDK/Gradle project support.
7. DAP framed transport and adapter process manager.
8. Delve launch/breakpoint/stack/variables/step/continue/terminate.
9. debugpy support; js-debug and JVM/Kotlin DAP after adapter validation.
10. Test path mapping, multi-root, restart, crash and OS-specific executable paths.

**Exit:** Go/Python language intelligence and debugger work end-to-end; other languages are declared supported only after passing the same test contract.

## Phase 7 — Production Readiness

1. OS build/signing/notarization/installers and release matrix.
2. Secure auto-update strategy with signed artifacts and protocol compatibility checks.
3. Crash recovery and diagnostic bundle redaction.
4. Credential store implementations/fallbacks per OS.
5. Security review of Tauri capabilities, child process permissions, filesystem and untrusted workspace config.
6. Performance profiling for large repository, huge terminal output, long sessions and multiple editors.
7. Accessibility and keyboard audit.
8. Upgrade/migration tests for settings, sessions, usage database and sidecar protocol versions.
9. Automated release pipeline and rollback plan.
10. User-facing docs, support diagnostics and release readiness checklist.

**Exit:** repeatable signed release and fresh-install end-to-end scenarios pass across declared support matrix.

## Cross-cutting architectural spikes required before implementation lock-in

- Go headless service composition and workspace multiplicity.
- JSON-RPC stdio transport framing/backpressure and process lifecycle.
- Monaco language client native LSP stdio bridge.
- Windows shell/command safety strategy and support scope.
- Rust PTY Windows implementation and shell/process semantics.
- macOS/Windows/Linux secrets and signing/update distribution.
