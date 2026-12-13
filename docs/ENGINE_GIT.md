# Workspace Git service

The headless engine owns one gitservice.Service per workspace. Coder Agent
read-only Git tools and desktop hosts use that same service through the
transport-neutral engine.EngineService contract. The renderer never executes
Git or receives general shell/process access.

## Host RPC methods

| Method | Request | Result |
| --- | --- | --- |
| git.repositories.list | Empty object | Workspace-relative repositories and worktrees |
| git.status.get | repository_path | Branch/upstream metadata, changed files and mutation snapshot tokens |
| git.diff.get | repository_path, optional path, staged, optional context_lines | Bounded staged or working-tree diff and preview snapshot token |
| git.stage | repository_path, paths, expected status and index snapshot IDs | Stages only the selected paths and returns fresh status |
| git.unstage | repository_path, paths, expected status and index snapshot IDs | Removes selected paths from the index and returns fresh status |
| git.discard | repository_path, path, expected diff snapshot ID | Discards working-tree changes for one path and returns fresh status |
| git.commit | repository_path, message, expected index snapshot ID | Commits the staged index and returns commit SHA plus fresh status |
| git.reset.soft | repository_path, expected HEAD, status and index snapshot IDs | Moves HEAD back one commit with --soft and returns fresh status |

All repository paths are relative to the canonical workspace root. A repository
at the workspace root is represented as ".". Diff and mutation paths are
relative to the selected repository. The service rejects absolute paths,
traversal, non-normalized mutation paths, duplicate selections, and symlinks
that resolve outside the selected repository or workspace.

## Mutation semantics

- Stage and unstage accept 1–100 exact repository-relative paths. Each request
  must carry both the current status snapshot and index snapshot returned by
  git.status.get. If either has changed, the request fails with
  failed_precondition and asks the UI to refresh.
- Stage uses git add with literal pathspecs. It can stage a working-tree
  change, an untracked file, or an explicit conflict resolution. It does not
  stage paths that are no longer changed.
- Unstage preserves working-tree contents. With an existing HEAD it uses
  git restore --staged; in an unborn repository it removes staged additions
  from the index with git rm --cached. Conflicted paths are rejected.
- Discard is restricted to one current working-tree path. The service
  regenerates the selected diff while holding the per-repository lock and
  compares its complete snapshot token with the preview the user confirmed.
  Tracked paths are restored from the index, preserving staged content.
  Untracked paths are removed with a path-scoped git clean -f. Conflicted
  paths are rejected. If the file changed after preview, discard is refused.
- Commit requires a non-empty message (maximum 64 KiB), configured author
  identity, no unresolved conflicts, and the current index snapshot. The message
  is sent through stdin to git commit --file -; it is never interpolated
  into a command. Git hooks and signing remain enabled. Only the staged index
  is committed; unstaged and untracked content is not added automatically.
- Undo latest commit runs git reset --soft HEAD~1. It requires the current HEAD
  SHA plus status and index snapshots, refuses stale state, the initial commit,
  conflicts and in-progress Git operations. The branch/ref moves back one
  commit; the index and working tree are preserved, so the undone commit's
  changes become staged. The UI requires explicit confirmation and warns that
  a remote branch is not changed; undoing a commit that was already pushed can
  make a later push non-fast-forward. No force push is attempted.
- The status response includes the current HEAD SHA, subject and whether it has
  a parent so the UI can identify and guard the undo action.
- The engine serializes requests per canonical repository/worktree. Stale
  snapshots are rejected; mutations are not silently retried.
- Large or special working-tree files remain diff-previewable, but do not
  receive a discard token when the service cannot safely fingerprint their
  contents within its snapshot limit. The UI must keep discard disabled when
  no snapshot token is returned.


## Branches and history

The Source Control host can inspect local/remote branch refs and recent commit
history through the same workspace-scoped Git service:

| Method | Request | Result |
| --- | --- | --- |
| git.branches.list | repository_path | Bounded local and remote branch names, commit IDs, upstreams and current marker |
| git.branch.create | repository_path, branch_name, expected_head_commit_sha | Creates a local branch at the reviewed HEAD without switching the worktree |
| git.branch.switch | repository_path, branch_name, expected HEAD/status/index snapshots, confirm_dirty | Switches to an existing local branch and returns fresh status |
| git.history.list | repository_path, optional limit and cursor | Stable, paginated commit summaries with bounded changed-file previews |

Branch names are validated by `git check-ref-format --branch` and are always
passed as individual arguments. Remote refs are informational; the initial
workflow does not fetch, pull, push, delete branches, or implicitly create a
tracking branch from a remote ref.

Branch creation requires the exact HEAD SHA shown by the status snapshot.
It does not change the current branch or working tree. A duplicate local branch
is rejected.

Branch switching requires current HEAD, porcelain status and index snapshots.
If the working tree or index contains changes, the caller must first display
those files and obtain explicit confirmation. A confirmation is not permission
to overwrite: the service uses ordinary `git switch` with no force/discard
option. Git refuses a switch that would overwrite local changes, and the service
returns the failure without retrying or cleaning the working tree. Switching is
blocked while a merge/rebase/cherry-pick/revert/bisect operation is active or
conflicts remain unresolved. The host must also block switching while editor
buffers are dirty; Git status cannot detect unsaved in-memory editor content.

History pages are bounded to 50 commits and the default page size is 20.
The first page captures the current HEAD; the opaque cursor carries that pinned
commit and the next offset, and is bound to the repository path. Later pages
remain anchored to that snapshot if new commits are added, but fail with a
refresh-required error if the captured HEAD is no longer an ancestor of the
current HEAD. Cursors are not authorization tokens. Each commit includes
bounded author/date/subject metadata and up to 12 changed paths; commit messages,
patch contents and arbitrary object data are not returned. Output, page offsets,
field lengths and changed-file summaries are capped.

Conflicts are presented from the existing porcelain-v2 status. The host shows
the active Git operation and conflicted paths, lets the user inspect the
corresponding diff/editor content, and refreshes status after the user resolves
and stages files. The engine does not auto-resolve conflicts or silently
continue/abort an in-progress merge/rebase. Existing stage operations may be
used for an explicitly reviewed resolution; commit remains blocked while
conflicted entries remain.

## Agent tools

The Agent registry exposes the shared read-only service through:

- git_repositories
- git_status
- git_diff

The registry created by Runtime receives the Runtime-owned Git service;
there is no second Git implementation in the Agent tool handlers. Git mutation
RPCs are host/UI operations and are not exposed as Agent tools.

## Safety and resource limits

- Git is invoked using a fixed executable and structured argument arrays; no
  shell command strings are constructed.
- Repository roots are resolved by Git and canonicalized before use.
- Git environment variables are removed so callers cannot redirect the index,
  worktree, configuration or executable behavior.
- External diff drivers and text-conversion filters are disabled.
- Interactive Git prompts and pagers are disabled.
- Repository discovery is capped at 128 results, 20,000 directories and depth
  16. Common generated/vendor directories are skipped.
- Status output is capped at 2 MiB and 2,000 file entries.
- Diff output is capped at 1 MiB. The DTO reports total bytes and whether the
  preview was truncated; binary results are marked explicitly.
- Discard snapshot hashing is bounded to regular files no larger than 32 MiB.
- Requests for the same repository are serialized through the shared service.
- Git being unavailable does not prevent engine startup; requests return a
  typed unavailable service error.

## Validation

From the Go engine repository:

```sh
make test
make lint
GOOS=darwin GOARCH=arm64 SIDECAR_TARGET_TRIPLE=aarch64-apple-darwin make build-engine-sidecar
```

The formatter target make fmt formats every Go file in the repository. For
a focused formatting pass, run gofmt on the changed Go files.

The desktop host has typed Rust/TypeScript adapters and a Source Control view.
Its P5-05 read-only discovery/status/diff scenarios remain in the companion
desktop validation guide at
https://github.com/LightenSoft/Coder-IDE/blob/main/docs/testing/phase-5-read-only-git.md.
P5-06 stage, unstage, discard and commit scenarios are documented in the
[Git mutation validation guide](https://github.com/LightenSoft/Coder-IDE/blob/main/docs/testing/phase-5-git-mutations.md).
