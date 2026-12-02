# Coder IDE — Project Status

- **Last updated:** 2026-12-02
- **Current phase:** Phase 0 — Architecture Audit and Project Baseline
- **Overall state:** In progress; Phase 0 documentation is published on its feature branch. GitHub Project setup, pinned-toolchain baseline and owner architecture review remain outstanding.
- **Repository:** [`Ubpat16/Coder`](https://github.com/Ubpat16/Coder)
- **Default branch / observed remote head:** `main` / `f580005a5705ef15cf4b8421d6ce39f3e65a003f` (`improved`)
- **Module / Go toolchain:** `github.com/ubpat16/coder`; `go 1.26.0`, `toolchain go1.27.4`
- **Audit provenance:** current `main` metadata plus selective live source reads, supplemented by the 2026-11-28 source archive for full tree inventory. The archive has no Git metadata. The owner confirmed the local worktree was clean on `phase-0/architecture-audit` at `1cfb5d3` before follow-up commits were added to the remote branch; this environment cannot inspect later local divergence.
- **Draft review PR:** [#1 — Phase 0: Architecture audit and project baseline](https://github.com/Ubpat16/Coder/pull/1); open against `main`, not merged.
- **GitHub Project:** [Coder IDE — Development Tracker](https://github.com/users/Ubpat16/projects/2) (Project #2; created and linked by the local bootstrap).
- **GitHub issues:** parent [#2](https://github.com/Ubpat16/Coder/issues/2); P0-00..P0-09 are [#3](https://github.com/Ubpat16/Coder/issues/3), [#4](https://github.com/Ubpat16/Coder/issues/4), [#5](https://github.com/Ubpat16/Coder/issues/5), [#6](https://github.com/Ubpat16/Coder/issues/6), [#7](https://github.com/Ubpat16/Coder/issues/7), [#8](https://github.com/Ubpat16/Coder/issues/8), [#9](https://github.com/Ubpat16/Coder/issues/9), [#10](https://github.com/Ubpat16/Coder/issues/10), [#11](https://github.com/Ubpat16/Coder/issues/11) and [#12](https://github.com/Ubpat16/Coder/issues/12).
- **Tracking verification:** the owner-reported bootstrap completed without errors, creating/reusing the 21 classification labels, reusing built-in Status, creating Phase/Priority/Size/Platform, and creating the parent plus ten child issues. Saved views, field option values and issue dependency relationships still require UI/CLI verification.

## Active work

- Phase 0 is a documentation-only overlay for `phase-0/architecture-audit`; no production Go, Rust or frontend source is changed.
- The live repository's `.github/workflows/ci.yml` runs an Ubuntu/macOS matrix with Go 1.27.4, `go mod tidy`, `go test ./...`, `go vet ./...` and `go build ./`.
- GitHub issue definitions, issue/PR templates and the idempotent bootstrap script are published. The bootstrap has created Project #2, fields, labels and issues #2–#12; saved views and relationship/field verification remain outstanding.

## Audit findings

- Product direction: Tauri 2 + Rust host, React + TypeScript + Vite renderer, and the existing Go agent as authoritative engine service.
- Current `cmd/coder` enters `internal/app.Run`; the app composition creates workspace-scoped session/usage/approval/agent dependencies and launches Bubble Tea. There is no `cmd/coder-engine` headless service or IPC implementation.
- `internal/agent.Engine` is reusable domain/runtime code but is constructed with one workspace, config, approval broker, activity broker and session store. Recommend one engine sidecar per open workspace for the first desktop release; multi-workspace multiplexing in one engine process is not assumed.
- Built-in workspace file tools have path/symlink checks, but approved shell commands run as the current OS user and are not OS-sandboxed.
- Live README documents macOS/Linux and Bash as current requirements. Windows is a target to engineer, not a currently supported platform.
- The latest observed commit includes `bin/coder`, while `.gitignore` contains `bin/*`; confirm whether this tracked executable is an intentional release artifact or accidental generated content before changing it.
- Live `README.md` links to `configs/coder.example.toml`, which does not exist at the audited head; `configs/config.toml` exists. Track this as a pre-existing documentation discrepancy rather than silently changing it during Phase 0.

## Verification status

- The existing source archive contains 58 non-test Go files and 57 Go test files across the command and internal packages; these are archive inventory counts, not a fresh count of live `main`.
- `gofmt -l` found no unformatted Go files in the archived snapshot.
- The available local Go toolchain in this environment is 1.23.2; `GOTOOLCHAIN=local go test ./...` stops before compilation because the module requires Go 1.26.0. The pinned Go 1.27.4 toolchain could not be downloaded because the environment could not resolve `proxy.golang.org`.
- Latest PR CI run #30 (`46851504078`, head `e71a50eb945fdffa1026e5c3af3211322e1164d9`): Ubuntu job failed and macOS job was cancelled. The same run #22 and #30 failed-job log downloads return `log not found`/`BlobNotFound`; failure cause is unverified. Inspect job step metadata with `gh api repos/Ubpat16/Coder/actions/jobs/143357127596` before attributing it to this documentation-only PR.
- The desktop toolchain is not installed here; no Tauri/Rust project exists yet.

## Remaining Phase 0 blockers

1. Verify Project #2 field options, item membership, parent/child and blocker relationships; create and verify all six agreed saved views.
2. Run the pinned Go 1.27.4 baseline in the local worktree; record tests, vet and build separately.
3. Retrieve and diagnose the PR CI failure if logs become available; do not infer the cause from the failed status alone.
4. Complete owner review of proposed ADRs and open architecture questions; Phase 0 must not be marked complete before these gates.

## Session log

See [`SESSION_LOG.md`](SESSION_LOG.md).
