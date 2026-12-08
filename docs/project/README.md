# Coder IDE — Project Tracking

Coder is evolving from a local-first Go AI coding agent with a Bubble Tea terminal interface into a full cross-platform desktop IDE. The existing Go CLI and agent capabilities remain the source implementation to preserve while the desktop shell is introduced incrementally.

## Sources of truth

| Concern | Source of truth |
|---|---|
| Individual work item, acceptance criteria, owner, dependencies | GitHub Issue |
| Execution state, phase, priority, size, platform, portfolio views | GitHub Projects V2 |
| Product direction, architecture, decisions and verified implementation notes | This repository under `docs/` |
| Code review and delivery evidence | Pull Request, linked to the issue |

Do not maintain a second task backlog in Markdown. `PHASE_0_PLAN.md` is the initial setup specification; after GitHub issues exist, update it with their URLs and keep task status in GitHub. `STATUS.md` is a short dashboard snapshot, not a duplicate issue tracker.

## GitHub project

- Name: **Coder IDE — Development Tracker**
- Repository: [`Ubpat16/Coder`](https://github.com/Ubpat16/Coder)
- Default branch observed during this audit: `main`
- Audited remote head: `f580005a5705ef15cf4b8421d6ce39f3e65a003f` (`improved`)
- Phase 0 branch: `phase-0/architecture-audit` (published; not merged).
- Draft review: [PR #1](https://github.com/Ubpat16/Coder/pull/1) (open; not merged).
- Project: [Coder IDE — Development Tracker](https://github.com/users/Ubpat16/projects/2) (Project #2, created by the local bootstrap).
- Tracking setup: see [`GITHUB_SETUP.md`](GITHUB_SETUP.md).
- Phase 0 parent issue: [#2](https://github.com/Ubpat16/Coder/issues/2).
- Phase 0 child issues: P0-00..P0-09 are GitHub issues [#3–#12](https://github.com/Ubpat16/Coder/issues/3).
- Local issue definitions: [`issues/`](issues/) retain scope and acceptance criteria; GitHub Issues are the execution ledger.

The Phase 0 branch has been pushed to GitHub, but has not been merged into `main`. The local bootstrap created Project #2, its Phase/Priority/Size/Platform fields, the classification labels, the parent issue and ten child issues. Verify field options, issue relationships and the six saved views in GitHub before marking P0-00 complete.

## Project workflow

`Backlog → Ready → In Progress → In Review → Done`; `Blocked` is a separate state that can be applied whenever progress cannot continue. Only move an issue to `Done` after its acceptance criteria and verification evidence are complete.

Use Project fields for `Phase`, `Priority`, `Size` and `Platform`; do not create duplicate labels for those dimensions. Use GitHub's native assignees and issue dependency relationships. Use `area:*` and `type:*` labels for classification.

## Starting a task

1. Read `docs/project/STATUS.md`.
2. Open the linked GitHub issue and verify that it is `Ready` and its dependencies are complete.
3. Read the relevant architecture document and ADRs.
4. Create a branch using the repository's established convention; if none exists, use `phase-<n>/<issue>-<short-description>`.
5. Implement only the issue's scope and acceptance criteria.
6. Run required tests and include exact commands/results in the PR.
7. Link the PR to the issue and move the issue to `In Review`.
8. After review and merge, update GitHub and the concise repository status/session log.

## Project phases

See [`ROADMAP.md`](ROADMAP.md) for the eight phase definitions and exit criteria. See [`DEFINITION_OF_DONE.md`](DEFINITION_OF_DONE.md) for completion rules.
