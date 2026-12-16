# [Phase 0] Architecture Audit and Project Baseline

## Objective

Establish durable project tracking and produce a source-verified, owner-reviewable architecture baseline for turning the existing Coder Go CLI/TUI into a full cross-platform desktop IDE.

## Scope

- Bootstrap GitHub Projects V2, issue labels, parent/child issues and dependencies.
- Audit the current Go codebase, tests, persistence, permissions, security and platform assumptions.
- Map the supplied Stitch designs to the target IDE.
- Document the proposed Tauri/Rust + React/TypeScript desktop boundary and Go engine integration.
- Produce the ordered Phase 1–7 roadmap and initial implementation backlog.

## Out of scope

- Any production Go, Rust or frontend feature implementation.
- Refactoring existing packages or changing public APIs.
- Replacing persistence, permission, provider or CLI behaviour.
- Starting Phase 1 before owner review.

## Child work items

- [ ] P0-00 — Establish GitHub Project and tracking infrastructure
- [ ] P0-01 — Existing repository and test baseline
- [ ] P0-02 — Go engine architecture audit
- [ ] P0-03 — Session, persistence and permission audit
- [ ] P0-04 — Stitch design and workflow mapping
- [ ] P0-05 — Desktop architecture and process design
- [ ] P0-06 — IPC protocol and engine lifecycle design
- [ ] P0-07 — LSP, DAP, terminal and Git assessment
- [ ] P0-08 — Security and cross-platform assessment
- [ ] P0-09 — Architecture documentation and implementation roadmap

## Phase 0 exit criteria

- Every child issue has verified evidence and disposition.
- GitHub Project configuration and manual-only UI configuration are verified.
- All architecture documents distinguish existing facts, accepted direction, proposed decisions and open questions.
- Phase 1–7 backlog is dependency-ordered and reviewable.
- Go test baseline has been run with a compatible toolchain in the real repository; failures and environment limitations are documented.
- Owner reviews and approves the architecture and Phase 1 scope.

## Risks

The audit is anchored to live `Ubpat16/Coder` `main` at `f580005a5705ef15cf4b8421d6ce39f3e65a003f`, with selective reads of the current app/agent/session/security files. The 2026-11-28 ZIP supplements the full source-tree inventory but is not treated as current Git metadata. The user's local worktree and uncommitted changes still require local verification.
