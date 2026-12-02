# Apply the Phase 0 Worktree Overlay

This is a documentation, issue-template and project-bootstrap overlay. It does not modify Go production code, tests, the existing CI workflow, or the Tauri/React application (which has not been started).

## 1. Confirm the target worktree

Run from the worktree created for this phase:

```bash
git rev-parse --show-toplevel
git branch --show-current
git status --short --branch
git remote get-url origin
```

Expected branch: `phase-0/architecture-audit`. Expected origin: `Ubpat16/Coder`. Confirm the worktree is clean before applying. If it contains changes, inspect and preserve them; do not reset or clean the worktree.

## 2. Check and apply the patch

Download `coder-ide-phase0.patch` to a location outside the repository, then run:

```bash
git apply --check /path/to/coder-ide-phase0.patch
git apply /path/to/coder-ide-phase0.patch
```

The patch is intended to add only new Phase 0 documents, ADRs, GitHub issue/PR templates, an implementation brief and the GitHub CLI bootstrap script. It must not overwrite `.github/workflows/ci.yml` or existing application source files.

## 3. Inspect before committing

```bash
git status --short
git diff --stat
git diff --check
bash -n scripts/phase0-github-bootstrap.sh
```

New files are untracked until added to Git, so `git diff` alone will not show their contents. Open `docs/project/STATUS.md`, `docs/architecture/` and `docs/project/issues/` before staging. Do not commit or push until the architecture and generated remote setup are reviewed.

## 4. Establish GitHub tracking

Follow [`GITHUB_SETUP.md`](GITHUB_SETUP.md). Start with the script's `DRY_RUN=1` mode. The script refuses to operate unless `gh repo view` resolves to `Ubpat16/Coder`; it requires GitHub CLI v2.94.0 or later, repo write access, the `project` OAuth scope and Python 3. Execute the write mode only after reviewing the dry run.

Saved Project views still require GitHub UI inspection/configuration. The script does not claim these are created automatically.

## 5. Record the local test baseline

The repo's live CI matrix uses Go 1.27.4 on Ubuntu and macOS. From the local worktree run:

```bash
go version
go mod tidy
go test ./...
go vet ./...
go build ./
```

Record the actual outputs in `SESSION_LOG.md` and update `STATUS.md`. A command that could not start because a toolchain or dependency is unavailable is a blocker, not a passing test and not an application test failure.

## 6. Do not begin Phase 1 yet

Phase 0 remains open until the local baseline is recorded, GitHub tracking and views are verified, and the proposed architecture decisions have been reviewed by the project owner. The Phase 1 backlog is draft-only.
