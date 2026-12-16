# Validate and Synchronize the Phase 0 Worktree

The Phase 0 overlay is already committed and published on `phase-0/architecture-audit`. It adds project/architecture documentation, issue/PR templates and a GitHub CLI bootstrap script. It does not modify Go production code, tests, the existing CI workflow or a desktop application.

## 1. Confirm and synchronize the target worktree

Run from the Phase 0 worktree:

```bash
git rev-parse --show-toplevel
git branch --show-current
git status --short --branch
git remote -v
git fetch Coder
git status -sb
```

Expected branch: `phase-0/architecture-audit`. The owner-confirmed remote name is `Coder`, pointing to `https://github.com/Ubpat16/Coder.git`. The assistant has added follow-up corrections to the same remote branch after the initial push. If the worktree is clean and behind, fast-forward it:

```bash
git pull --ff-only Coder phase-0/architecture-audit
```

Do not reset, clean or overwrite local changes. If the worktree is not clean, inspect and preserve them before synchronizing.

## 2. Validate the published overlay

```bash
git diff --check Coder/main...HEAD
bash -n scripts/phase0-github-bootstrap.sh
```

Review `docs/project/STATUS.md`, `docs/architecture/` and `docs/project/issues/`. New files are committed on the feature branch; no patch reapplication is needed.

## 3. Establish GitHub tracking

Follow [`GITHUB_SETUP.md`](GITHUB_SETUP.md). Start with the script's `DRY_RUN=1` mode. The script requires a configured Git remote URL pointing to `Ubpat16/Coder`, queries that repository explicitly through `gh`, and requires GitHub CLI v2.94.0 or later, repository write access, the `project` OAuth scope and Python 3. Execute write mode only after reviewing the dry run.

Saved Project views still require GitHub UI inspection/configuration. The script does not claim these are created automatically.

## 4. Record the local test baseline

The repo's live CI matrix uses Go 1.27.4 on Ubuntu and macOS. From the local worktree run:

```bash
go version
go mod tidy
go test ./...
go vet ./...
go build ./
```

Record the actual outputs in `SESSION_LOG.md` and update `STATUS.md`. A command that could not start because a toolchain or dependency is unavailable is a blocker, not a passing test and not an application test failure.

## 5. Do not begin Phase 1 yet

Phase 0 remains open until the local baseline is recorded, GitHub tracking and views are verified, and the proposed architecture decisions have been reviewed by the project owner. The Phase 1 backlog is draft-only.
