# Phase 0 — Architecture Audit and Project Baseline

**Goal:** establish traceable project tracking and a verified architecture before any desktop implementation. Production application code is out of scope.

## Work items

Issue IDs below are stable local identifiers. They are not GitHub issue numbers until remote issue creation is verified. The parent issue definition is [`issues/PARENT.md`](issues/PARENT.md); child issue definitions are [`issues/P0-00.md`](issues/P0-00.md) through [`issues/P0-09.md`](issues/P0-09.md).

| ID | Task | Priority | Size | Area | Status in this audit |
|---|---|---:|---:|---|---|
| P0-00 | [#3 — Establish GitHub Project and tracking infrastructure](https://github.com/Ubpat16/Coder/issues/3) | P0 | M | architecture/docs | Project #2, fields, labels, parent/child issues created; views and relationship verification outstanding |
| P0-01 | [#4 — Existing repository and test baseline](https://github.com/Ubpat16/Coder/issues/4) | P1 | M | architecture/testing | Live `main` and local branch/remote/clean status verified; pinned-toolchain checks outstanding |
| P0-02 | [#5 — Go engine architecture audit](https://github.com/Ubpat16/Coder/issues/5) | P1 | L | backend/agent | Draft source audit completed; local diff and runtime validation outstanding |
| P0-03 | [#6 — Session, persistence and permission audit](https://github.com/Ubpat16/Coder/issues/6) | P1 | L | backend/security | Draft source audit completed; local diff and runtime validation outstanding |
| P0-04 | [#7 — Stitch design and workflow mapping](https://github.com/Ubpat16/Coder/issues/7) | P1 | M | frontend/docs | Mapped all ten supplied screens; owner review outstanding |
| P0-05 | [#8 — Desktop architecture and process design](https://github.com/Ubpat16/Coder/issues/8) | P1 | L | desktop/architecture | Proposed design documented; owner review pending |
| P0-06 | [#9 — IPC protocol and engine lifecycle design](https://github.com/Ubpat16/Coder/issues/9) | P1 | L | backend/desktop | Draft contract documented; implementation/validation pending |
| P0-07 | [#10 — LSP, DAP, terminal and Git assessment](https://github.com/Ubpat16/Coder/issues/10) | P1 | L | editor/terminal/debugger | Research and source assessment documented; prototype validation pending |
| P0-08 | [#11 — Security and cross-platform assessment](https://github.com/Ubpat16/Coder/issues/11) | P1 | L | security/desktop | Risks documented; platform matrix testing pending |
| P0-09 | Architecture docs and implementation roadmap | P1 | L | architecture/docs | Draft docs and roadmap produced; owner review pending |

## Published GitHub tracking

- Project: [Coder IDE — Development Tracker #2](https://github.com/users/Ubpat16/projects/2).
- Parent issue: [#2](https://github.com/Ubpat16/Coder/issues/2).
- Child issues: P0-00 through P0-09 are GitHub issues #3 through #12 in the same order as the table.

## Dependency graph

```mermaid
graph TD
  P00[P0-00 Tracking setup]
  P01[P0-01 Repository baseline]
  P02[P0-02 Go architecture]
  P03[P0-03 Persistence and permissions]
  P04[P0-04 Stitch mapping]
  P05[P0-05 Desktop architecture]
  P06[P0-06 IPC and lifecycle]
  P07[P0-07 LSP DAP PTY Git]
  P08[P0-08 Security and cross-platform]
  P09[P0-09 Final architecture and roadmap]
  P01 --> P02
  P01 --> P03
  P01 --> P05
  P02 --> P05
  P02 --> P06
  P03 --> P06
  P05 --> P06
  P01 --> P07
  P05 --> P07
  P02 --> P08
  P03 --> P08
  P05 --> P08
  P06 --> P08
  P07 --> P08
  P00 --> P09
  P01 --> P09
  P02 --> P09
  P03 --> P09
  P04 --> P09
  P05 --> P09
  P06 --> P09
  P07 --> P09
  P08 --> P09
```

## Acceptance criteria by issue

### P0-00 — Establish tracking infrastructure

- Confirm at least one local Git remote resolves to `Ubpat16/Coder` and the repository default branch is `main`. The owner verified the remote named `Coder`; the bootstrap must not assume a remote named `origin`.
- Reuse an existing `Coder IDE — Development Tracker` project if present; otherwise create it under the correct owner.
- Configure Status, Phase, Priority, Size and Platform fields without duplicating built-in fields.
- Create Development Board, Roadmap, Phase 0, Blockers, My Work and Backlog views.
- Create missing `area:*`, `type:*` and `needs-triage` labels only.
- Create parent and child Phase 0 issues, add all to the project and represent dependencies.
- Verify project URL, fields, views, labels and issue numbers; record them in this document and `STATUS.md`.

**Risk:** The feature branch is published, but remote tracking resources are not. Use the local authenticated GitHub CLI bootstrap and finish saved-view configuration through the GitHub UI.

### P0-01 — Repository and test baseline

- Record root tree, module path, Go/toolchain requirements, CLI entry point, build/test/lint targets and existing CI/workflows.
- Record source/test counts and existing documentation/templates.
- Run `go test ./...`, `go vet ./...`, `gofmt -l`, and build if the pinned toolchain is available.
- Separate a command that could not start from a test failure.
- Preserve existing failures; do not fix production code in Phase 0.

### P0-02 — Go engine audit

- Map package ownership and the current CLI→app→agent/tools/TUI boot path.
- Document provider selection/streaming, agent construction, harness integration, tool registry and cancellation.
- Identify stable reusable services and missing headless entry point/API.
- Verify that desktop integration does not make Go import React/Tauri or duplicate business logic.

### P0-03 — Persistence and permissions audit

- Document JSONL transcript store, Agentic durable journal, planning sidecars, SQLite usage persistence and recovery.
- Document approval broker lifecycle and tool authorization rules.
- Identify approval persistence/reconnect gaps and uncertain tool execution rules.
- Document secrets and telemetry privacy posture.

### P0-04 — Stitch mapping

- Inspect all ten `code.html` screens in the supplied archive.
- Map visible content/actions to IDE feature ownership.
- Identify what the mocks do not specify; do not infer hidden functionality.

### P0-05 — Desktop architecture

- Document process ownership and feature boundaries for Tauri/Rust, React and Go.
- Propose sidecar supervision and cross-platform packaging.
- Separate interactive terminal PTY from agent command tools.
- Define file-change and unsaved-buffer reconciliation expectations.

### P0-06 — IPC and engine lifecycle

- Define protocol versioning, envelopes, methods, events, IDs, errors, cancellation, output bounds and reconnect/reconciliation.
- Define stdout/stderr discipline and engine startup/shutdown/version handshake.
- Do not replay uncertain tool calls after restart.
- Identify what must be prototyped against the actual Agentic stream/approval APIs.

### P0-07 — LSP, DAP, terminal and Git

- Evaluate Monaco language client compatibility and transport bridge requirements.
- Document adapter processes and LSP/DAP framing separately from the Coder IPC transport.
- Evaluate portable-pty and xterm.js lifecycle.
- Plan Git CLI integration and tests.

### P0-08 — Security and cross-platform

- Threat-model frontend→Rust commands, Rust→Go process, agent tools, PTY sessions, filesystem, secrets and external language/debug processes.
- Document Tauri capability minimization, path/symlink checks, approval authority and shell limitations.
- List OS-specific launch, shell, path, credential, signing and packaging constraints.

### P0-09 — Architecture documentation and roadmap

- Complete all architecture docs and material ADRs.
- Convert recommendations/open questions into explicit owner-review items.
- Produce dependency-ordered Phase 1–7 epics and independently verifiable tasks.
- Ensure Phase 0 completion is not claimed while remote tracking/test blockers remain unresolved.

## Phase 0 exit gate

Phase 0 is ready for owner review when the static audit and documentation are complete, GitHub tracking setup is applied in the real repository, the pinned-toolchain test baseline is recorded, and all open decisions are listed. Phase 0 is not complete solely because documentation exists.
