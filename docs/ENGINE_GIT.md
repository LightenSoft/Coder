# Workspace Git service

The headless engine exposes a single read-only `gitservice.Service` per
workspace. Coder Agent tools and desktop hosts use that same service through
the transport-neutral `engine.EngineService` contract.

## Host RPC methods

| Method | Request | Result |
| --- | --- | --- |
| `git.repositories.list` | Empty object | Workspace-relative repositories and worktrees |
| `git.status.get` | `repository_path` | Branch/upstream metadata and changed-file status |
| `git.diff.get` | `repository_path`, optional `path`, `staged`, optional `context_lines` | Bounded staged or working-tree diff |

All repository paths are relative to the canonical workspace root. A repository
at the workspace root is represented as `.`. Diff paths are relative to the
selected repository. The service rejects absolute paths, traversal, and
symlinks that resolve outside the selected repository or workspace.

## Agent tools

The Agent registry exposes the same service through:

- `git_repositories`
- `git_status`
- `git_diff`

The registry created by `Runtime` receives the Runtime-owned Git service;
there is no second Git implementation in the Agent tool handlers.

## Safety and resource limits

- Git is invoked using a fixed executable and structured argument arrays; no
  shell command strings are constructed.
- Repository roots are resolved by Git and canonicalized before use.
- Git environment variables are removed so callers cannot redirect the index,
  worktree, config injection or executable behavior.
- External diff drivers and text-conversion filters are disabled.
- Interactive Git prompts and pagers are disabled.
- Repository discovery is capped at 128 results, 20,000 directories and depth
  16. Common generated/vendor directories are skipped.
- Status output is capped at 2 MiB and 2,000 file entries.
- Diff output is capped at 1 MiB. The DTO reports the total byte count and
  whether the preview was truncated; binary results are marked explicitly.
- Requests for the same repository are serialized through the shared service.
- Git being unavailable does not prevent engine startup; requests return a
  typed `unavailable` service error.

This phase is read-only. Staging, unstaging, discarding, committing, switching
branches, and other Git mutations are intentionally deferred to the next Git
phase.

## Validation

From the Go engine repository:

```sh
make test
make lint
GOOS=darwin GOARCH=arm64 SIDECAR_TARGET_TRIPLE=aarch64-apple-darwin make build-engine-sidecar
```

The formatter target `make fmt` formats every Go file in the repository. For
a focused formatting pass, run `gofmt` on the changed Go files.

The desktop host has its own typed Rust/TypeScript adapters and Source Control
view. Its manual scenarios are documented in the companion
[desktop validation guide](https://github.com/LightenSoft/Coder-IDE/blob/main/docs/testing/phase-5-read-only-git.md).
