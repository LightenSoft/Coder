# Development Workflow

## Start of session

1. Read `docs/project/STATUS.md`.
2. Confirm the live Git branch and working tree are clean or understand every existing change before editing.
3. Open the Ready GitHub issue; confirm the Phase, priority, platform, dependencies and acceptance criteria.
4. Read the relevant architecture docs and ADRs.
5. State the planned file/package impact before making a non-trivial change.

## Branching and delivery

If the repository has no established convention, use `phase-<n>/<issue-number>-<short-description>`. Keep changes scoped to one issue. Do not combine unrelated cleanups with feature work.

For each task:

1. Implement the smallest coherent change that satisfies the issue.
2. Add or update unit tests at the package boundary.
3. Add integration or end-to-end tests when processes, IPC, OS behaviours or persistence are involved.
4. Run formatter, focused tests, full tests and static analysis as appropriate.
5. Inspect `git diff --check`, `git diff` and `git status`; check for secrets and generated files.
6. Open a PR and link the issue using `Closes #<number>` only when the PR truly completes the issue.
7. Include exact test commands and results, UI evidence when relevant, risks and follow-up issues.
8. Move issue to In Review; only move to Done after review/merge and the Definition of Done.
9. Update `STATUS.md` and append a concise `SESSION_LOG.md` entry for meaningful milestones.

## Implementation task contract

**Before implementation:** report issue, objective, acceptance criteria, dependencies, verified existing APIs, intended changes and risks.

**After implementation:** report files changed, behaviour delivered, test commands/results, acceptance criteria met/not met, regressions considered, unresolved questions and recommended next Ready issue.

The implementer must not self-approve plans, widen permission scopes, silently change APIs, or claim tests passed without output proving it.

## Status semantics

- Backlog: identified but not ready for work.
- Ready: scoped, understood, dependencies satisfied and acceptance testable.
- In Progress: actively being implemented.
- In Review: implementation submitted for review/verification.
- Blocked: cannot proceed; body/comment explains the blocker and its owner or resolution path.
- Done: accepted, merged and meets `DEFINITION_OF_DONE.md`.

## Project documentation

GitHub Issues are the task ledger. `ROADMAP.md` holds phase goals/exit gates. `STATUS.md` is a concise snapshot. `SESSION_LOG.md` is chronological engineering memory. Architecture docs and ADRs explain current verified implementation and approved/proposed design; do not let status notes become a second backlog.
