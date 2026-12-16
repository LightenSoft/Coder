# GitHub Tracking Setup

## Repository and remote state verified during this audit

- Repository: [`Ubpat16/Coder`](https://github.com/Ubpat16/Coder)
- Default branch: `main`
- Observed main head: `f580005a5705ef15cf4b8421d6ce39f3e65a003f` (`improved`)
- Phase 0 branch: `phase-0/architecture-audit` was pushed successfully by the repository owner and tracks the `Coder/phase-0/architecture-audit` remote branch.
- Local verification: the owner confirmed the worktree was clean on that branch at commit `1cfb5d3` before the follow-up bootstrap correction commits. This environment cannot inspect the Mac worktree directly; fast-forward it before running the latest script.
- Project created: [Coder IDE — Development Tracker, Project #2](https://github.com/users/Ubpat16/projects/2).
- Parent issue: [#2](https://github.com/Ubpat16/Coder/issues/2). Child issues: P0-00..P0-09 are #3 through #12 respectively.
- Bootstrap output confirmed creation/reuse of the Phase, Priority, Size and Platform fields, with the built-in Status field reused; 21 labels were created. The script completed its post-write field/item/issue verification commands.
- Manual verification remains: inspect custom field option values, issue membership and parent/child/blocker relationships, then create/verify the six saved views.

## Prerequisites

- Run from the root of the intended Coder worktree. At least one configured Git remote must point to `https://github.com/Ubpat16/Coder.git` (SSH is also accepted); the bootstrap detects the matching remote by URL and does not require it to be named `origin`.
- GitHub CLI installed and authenticated with repository write permission.
- GitHub CLI `project` OAuth scope. Check with `gh auth status`; add it with `gh auth refresh -s project` if missing.
- GitHub CLI **v2.94.0 or later** for the issue parent/dependency operations used by the bootstrap.
- Python 3 for JSON parsing in the bootstrap script.

Never paste tokens into shell commands or project documentation. `gh auth status` is sufficient to check authentication without exposing credentials.

## Bootstrap safely

First inspect the worktree and configured remotes. The script does not modify local application files, but its non-dry-run mode creates remote labels, a Project and issues.

```bash
git status --short --branch
git remote -v
gh repo view Ubpat16/Coder
gh --version
gh auth status
bash -n scripts/phase0-github-bootstrap.sh
DRY_RUN=1 bash scripts/phase0-github-bootstrap.sh
```

Review the dry-run output and confirm it resolves to `Ubpat16/Coder`. Then execute:

```bash
bash scripts/phase0-github-bootstrap.sh
```

The script is designed to be rerunnable: it reuses a Project with the exact title, exact-title issues and existing labels; it only creates missing fields/labels and adds missing blocker relationships. It validates that a configured Git remote points to the expected repository, then queries that repository explicitly through `gh`. It never assigns users, closes issues or changes production code. Existing field options are not overwritten.

## Created remote resources

- Project #2: [Coder IDE — Development Tracker](https://github.com/users/Ubpat16/projects/2).
- Parent issue [#2](https://github.com/Ubpat16/Coder/issues/2).
- P0-00..P0-09: issues [#3–#12](https://github.com/Ubpat16/Coder/issues/3).
- The owner-reported bootstrap completed successfully and executed its final read-back checks for project fields, project items and issue listing. The GitHub connector available in this session cannot read Projects V2 items directly, so visual verification remains an owner-side check.

## What the script configures

Project: **Coder IDE — Development Tracker** under the repository owner `Ubpat16`.

Fields:

- Status (target options): Backlog, Ready, In Progress, In Review, Blocked, Done. The bootstrap reuses the built-in Status field and does not overwrite its existing options; add/rename the options in the Project UI, put Backlog first, and verify the resulting values before setting issue status.
- Phase: Phase 0 — Architecture Audit; Phase 1 — Desktop Foundation; Phase 2 — Workspace and Editor; Phase 3 — Go Engine Integration; Phase 4 — Agent Experience; Phase 5 — Terminal and Git; Phase 6 — LSP and Debugging; Phase 7 — Production Readiness.
- Priority: P0 — Critical; P1 — High; P2 — Medium; P3 — Low.
- Size: XS; S; M; L; XL.
- Platform: Cross-platform; macOS; Windows; Linux; N/A.

Labels: the specified `area:*`, `type:*` and `needs-triage` labels. Task-specific labels are applied to the Phase 0 issues.

Issues: one parent issue and P0-00 through P0-09 child issues under `docs/project/issues/`. Existing issues with exact matching titles are reused.

Dependencies: issue relationships follow `PHASE_0_PLAN.md` and child definitions. The script handles both nested `{nodes:[...]}` and flat list shapes when checking blockers.

## Manual GitHub UI configuration and verification

The GitHub CLI can create projects, fields, add/edit items and link repositories, but the agreed saved views and project workflow settings must be confirmed/configured in GitHub's Project UI. Do not mark P0-00 complete until verified.

Create or reconfigure these views without duplicates:

1. **Development Board:** Board grouped by Status.
2. **Roadmap:** Table or board grouped by Phase; show Status, Priority, Size, Platform and Assignee.
3. **Phase 0:** filter `Phase = Phase 0 — Architecture Audit`.
4. **Blockers:** filter `Status = Blocked`.
5. **My Work:** filter to issues assigned to the current user (`assignee: @me` or equivalent UI filter).
6. **Backlog:** show Backlog and Ready items; use two views if the filter UI cannot express OR.

Also configure the built-in Status options to the six target values (the script intentionally does not mutate an existing Status field), put Backlog first, set the Phase 0 issues to Backlog, verify each custom field and the parent/child/blocker relationships, and test any auto-add workflow before relying on it.

## Verification commands

```bash
gh project list --owner Ubpat16 --limit 100
gh project field-list <project-number> --owner Ubpat16 --limit 100
gh project item-list <project-number> --owner Ubpat16 --limit 1000
gh issue list --repo Ubpat16/Coder --state all --limit 1000
gh label list --repo Ubpat16/Coder --limit 1000
```

Record the verified Project URL and issue URLs in `STATUS.md` and `PHASE_0_PLAN.md`. Keep `SESSION_LOG.md` chronological. Do not record URLs/issue numbers before checking remote state.

## Official references

- [GitHub CLI Projects and required scope](https://cli.github.com/manual/gh_project)
- [Create a Project](https://cli.github.com/manual/gh_project_create)
- [Create Project fields](https://cli.github.com/manual/gh_project_field-create)
- [Add an issue to a Project](https://cli.github.com/manual/gh_project_item-add)
- [Edit Project items](https://cli.github.com/manual/gh_project_item-edit)
- [Create and edit issues, parent and blocker relationships](https://cli.github.com/manual/gh_issue_create)
- [Create labels](https://cli.github.com/manual/gh_label_create)
