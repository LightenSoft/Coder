# Existing Codebase Audit

## Audit provenance and confidence

Audit anchor: live GitHub repository `Ubpat16/Coder`, default branch `main`, observed head `f580005a5705ef15cf4b8421d6ce39f3e65a003f` (`improved`). Live `README.md`, `go.mod`, `.github/workflows/ci.yml`, `docs/ARCHITECTURE.md` and selected runtime files (`internal/app/app.go`, `internal/agent/engine.go`, `internal/session/store.go`, approval, command-safety and tool packages) were fetched from that head. The Library snapshot `coder-full-project-2026-11-28.zip` supplements the live reads for the full tree/package/test inventory; it predates the current head and has no `.git` metadata. Exact line ranges and source counts below refer to that archive unless explicitly stated otherwise. On 2026-12-02 the owner confirmed that the local `Coder-phase-0` worktree was clean on branch `phase-0/architecture-audit` at `1cfb5d3`, with a remote named `Coder` pointing to `https://github.com/Ubpat16/Coder.git`; that branch was pushed successfully. Follow-up corrections were then committed to the remote branch, so the local checkout must be fast-forwarded before running the updated bootstrap. The Mac worktree itself is not mounted in this environment.

The 2026-11-28 archive root has `cmd/`, `internal/`, `configs/`, `docs/`, `README.md`, `Makefile`, `go.mod` and `go.sum`; it predates the current repository CI workflow. Live `main` contains `.github/workflows/ci.yml`, but no `desktop/`, `src-tauri/` or frontend application was found in the audited repository tree/snapshot.

## Repository inventory

- 58 non-test Go files and 57 `_test.go` files (115 Go files total).
- 21 internal packages plus the `cmd/coder` package.
- Existing docs: `ARCHITECTURE.md`, `SECURITY.md`, `OBSERVABILITY.md`, `WEB_RESEARCH.md`, `UI_SCROLL_PERFORMANCE.md` and `patch-011.md`.
- Build workflow: `make build`, `make test` (`go test ./...`), `make lint` (`go vet ./...`), and `make fmt` (`gofmt`).
- Live `go.mod` declares `go 1.26.0` and `toolchain go1.27.4`.
- Live CI at `.github/workflows/ci.yml` runs on `ubuntu-latest` and `macos-latest`, installs Go 1.27.4, and runs `go mod tidy`, `go test ./...`, `go vet ./...` and `go build ./`.
- Live README currently lists macOS or Linux (AMD64/ARM64) and Bash at `/bin/bash` as requirements. Windows support is a product target, not a currently documented/supported platform.
- The latest observed commit file list includes `bin/coder` while `.gitignore` contains `bin/*`. Confirm whether this tracked executable is an intentional release artifact or an accidental generated file before changing repository hygiene or release workflows.
- Live `README.md` links to `configs/coder.example.toml`, but that path returns 404; `configs/config.toml` exists. Treat this as pre-existing documentation drift and decide whether to correct the link or restore the expected example file in a separately scoped issue.

## Entry point and composition

`cmd/coder/main.go:14-40` implements the `coder` command, flag parsing and call into `app.Run`. `internal/app/app.go:46-235` is the runtime composition root. It configures logging/OTel, loads config, resolves the cwd/workspace, discovers and persists model selection, detects command profiles, creates workspace-scoped sessions, initializes optional SQLite usage/cost storage, creates approval/activity brokers and plan subscriptions, constructs `agent.Engine`, then constructs and runs a Bubble Tea program.

**Implication:** `app.Run` is currently terminal-UI oriented. Reusing domain packages is realistic, but desktop requires a new composition boundary and engine service API. Do not turn the current TUI executable into a background server by simply suppressing Bubble Tea; explicitly separate CLI presentation from reusable runtime services.

## Package responsibility map

| Package | Verified responsibility | Desktop reuse/adapter assessment |
|---|---|---|
| `activity` | Agent/tool lifecycle event broker and instrumentation. | Reuse event domain; add stable serialized event DTOs and bounded subscriber handling. |
| `agent` | Builds provider-backed Agentic agent, tool registry, durable harness; run/close/recover. | Reuse domain; wrap behind a transport-neutral `EngineService`; avoid importing TUI types. |
| `app` | CLI runtime composition, config, workspace, model/session/usage setup and Bubble Tea startup. | Split composition for CLI vs headless service; keep current CLI flow intact. |
| `approval` | Request/reply broker for per-tool approval. | Reuse backend authority; add pending-approval IDs and reconnect-safe snapshots/events at service boundary. Current broker channels are in-memory and blocking. |
| `commandsafety` | Deterministic Bash command parsing/risk policy and approval profiles. | Reuse where Bash is selected; Windows needs explicit shell grammar/policy strategy, not a naive PowerShell pass-through. |
| `config` | TOML config defaults, validation, paths, provider and workspace preferences. | Reuse initially; define platform-specific defaults and secret-store adapter later. |
| `cost` | Pricing registry, calculator, aggregate/report service. | Reuse query/report domain; expose typed IPC DTOs. |
| `executil` | Bounded external-process output and streaming helpers. | Reuse for agent non-interactive commands with OS-specific process adapter; not a PTY replacement. |
| `instructions` | Layered global/project instruction loading. | Reuse; workspace changes must reload scope safely. |
| `model` | Provider/model connection, discovery, preflight, retries and streaming wrapper. | Reuse behind engine service; provider API keys remain on Go/backend side. |
| `notify` | Native best-effort OS notifications. | Reuse selectively; test OS commands and avoid blocking agent engine. |
| `observability` | OTel provider, spans, metrics/log export and privacy defaults. | Reuse; engine sidecar should have bounded graceful shutdown and avoid high-risk content. |
| `session` | JSONL transcript store, planning workflow/plan persistence, active session metadata. | Reuse as source of truth; introduce summary/snapshot APIs instead of exposing file internals. |
| `ssh` | OpenSSH invocation and host alias validation. | Reuse only where configured; platform availability and user approval remain explicit. |
| `storage` | SQLite usage repository and async usage recorder. | Reuse in Go engine; DB lifetime owned by process and flushed on graceful shutdown. |
| `toolbudget` | Run-level tool budget enforcement. | Reuse unchanged if engine stream lifecycle stays the same. |
| `tools` | Typed tools, workspace access, approval-aware file mutation, Bash command evaluation, SSH and web tools. | Reuse under Go policy boundary; never expose raw tools to the renderer. |
| `tui` | Bubble Tea v2 app, conversation, plan/approval/activity/cost/help/session UI. | Retain for CLI; desktop recreates presentation in React. Do not import TUI from engine service. |
| `usage` | Provider usage record and filter contracts. | Reuse query DTOs where safe. |
| `websearch` | Optional Tavily-backed search/fetch tools. | Reuse provider/tool side; preserve secret and untrusted-content handling. |
| `workspace` | Canonical workspace root and traversal/symlink checks. | Reuse for built-in tools; do not represent it as an OS sandbox. |

## Agent lifecycle

`internal/agent/engine.go` constructs the LLM, layered instructions, instrumentation, plan-aware model, Agentic runner and tool registry. The harness adapter exposes streaming, session close and recovery operations. Recovery checks the durable harness snapshot. Started tools without a persisted result are treated as unknown outcome and explicitly resolved before continuation; do not automatically replay them. These responsibilities were checked against the live engine/harness source, with the archived source used for the detailed line map.

The archived `internal/tui/model.go` defines small `ChatEngine`, `SessionRecoverer` and `SessionCloser` interfaces locally in the TUI package. They are helpful seams but not a public application service contract. A new service contract should live below both TUI and future desktop adapters.

## Tool and permission model

`internal/tools/registry.go:93-151` registers read-only list/search/read and Git status/diff tools. Mutating `write_file`, `edit_file`, `apply_patch` and `move_file` use a separate configurable `auto_approve_file_mutations` setting (`registry.go:154-205,304-313`). `run_command` uses `commandsafety.EvaluateWithProfiles` and configured strict/balanced/trusted policy (`registry.go:223-281`); high-risk commands are blocked, other commands are individually approved unless policy allows them. SSH is separately approval-gated (`registry.go:206-219`). `requireApprovedPlan` blocks workspace-changing tools until user-approved plan execution (`registry.go:315-345`).

`internal/approval/broker.go:10-23,29-63` carries `ToolUse`, risk metadata and a one-shot reply channel; the channel is in-memory and unbuffered for request delivery. The desktop bridge needs to surface pending items, correlate approval IDs and handle cancellation/reconnect. UI state is not authorization.

## Filesystem/process behaviour

`internal/workspace/workspace.go:14-30,33-75` canonicalizes workspace root, rejects traversal and existing symlinks resolving outside it, and checks parent symlinks for not-yet-created paths. `docs/SECURITY.md:23-29` explicitly says these are guardrails for built-in file tools, not a sandbox: approved commands run with the current OS user's permissions.

`internal/tools/operations.go:234-248,251-285,288-362` performs guarded write/edit/move operations and writes files atomically using a temporary file, sync, close and rename. Patch application uses `git apply --check` before applying. `internal/executil/process.go` bounds and streams non-interactive process output.

A material portability blocker: the archived `internal/tools/registry.go` describes `run_command` as Bash and invokes `/bin/bash -lc`; live README still specifies macOS/Linux and Bash at `/bin/bash`. Windows support requires an explicit supported-shell matrix and command-safety design; merely choosing PowerShell as an alternate executable would not make the Bash parser safe for PowerShell syntax.

## Session, plan and cost persistence

`internal/session/store.go:63-80` creates a workspace-hashed session directory and a separate Agentic harness subtree. Transcript records are JSONL append-only and fsynced (`store.go:227-251`); transcript and history readers reconstruct visible history (`store.go:254-331`). Session summaries are derived from session records (`store.go:334-388`). Planning APIs persist separate workflow and plan state; principal operations include `StartPlanning`, `ProposeRecommendation`, `DecideRecommendation`, `FinalizeRecommendations`, `DecidePlanApproval` and `WaitForPlanningGate` (`internal/session/planning.go:88-160,236-380,481-568`).

`internal/app/app.go:133-165` initializes optional `usage.sqlite3`, async usage recorder and pricing registry; cost tracking failure is non-fatal. `internal/storage/usage_sqlite.go:14-58` defines the SQLite usage schema; async queue/flush/close APIs are at `storage/usage_sqlite.go:233-333`. Keep usage writes and price snapshots in Go rather than mirror them in React/Rust.

## Observability and secrets

`docs/OBSERVABILITY.md:3-60` documents optional OTLP/HTTP and Logfire setup. Privacy defaults intentionally exclude prompts, responses, reasoning, tool args/results, file content, workspace paths, keys and environment variables (`OBSERVABILITY.md:76-85`). Session/run IDs and provider/model metadata may still be present. `internal/config/config.go` stores provider endpoint and key-source configuration; README recommends environment-based API keys. Desktop should add OS credential storage without copying secrets into frontend state or child-process command lines.

## Baseline test results in audit environment

| Check | Result | Interpretation |
|---|---|---|
| `gofmt -l $(find cmd internal -name '*.go')` | No files listed | Formatting scan found no unformatted Go source in this snapshot. |
| `go version` | Tried downloading Go 1.27.4; failed resolving `proxy.golang.org` | Pinned toolchain could not be installed in this environment. |
| `GOTOOLCHAIN=local go version` | `go1.23.2` | Available local toolchain is below module requirement. |
| `GOTOOLCHAIN=local go test ./...` | Refused: module requires Go >=1.26.0 | Tests did not compile or execute; this is an environment blocker, not a test failure/pass. |
| `git status --short --branch` | Owner-confirmed clean at `1cfb5d3` on `phase-0/architecture-audit` | The owner also confirmed remote `Coder` points to `Ubpat16/Coder` and the branch push succeeded. Follow-up remote commits require a local fast-forward before bootstrap execution. |
| `rustc`, `cargo`, `gh` | Not installed in this audit environment | Rust/desktop build and local GitHub CLI bootstrap were not run here. The user can run the bootstrap in the local worktree. |
| Node | v22.16.0 | Available, but no frontend project exists in the archive to install/build. |

The audit did not apply any production or test source patch. PR CI run #30 (`46851504078`, head `e71a50eb945fdffa1026e5c3af3211322e1164d9`) reported an Ubuntu job failure and macOS cancellation; failed-job log downloads returned `BlobNotFound`, so the cause is unverified. Inspect job step metadata locally before attributing it to this documentation-only change. Reconcile the user's local worktree with the remote branch before interpreting test failures; no claims are made about uncommitted changes in that worktree.

## Open questions

- Fast-forward the local worktree from `Coder/phase-0/architecture-audit` to include follow-up bootstrap/documentation corrections, then confirm it remains clean. The branch is based on the audited `main` head `f580005a5705ef15cf4b8421d6ce39f3e65a003f`.
- Run pinned Go 1.27.4 tests/vet/build against the actual local worktree; Go 1.23.2 here cannot compile this module.
- Which OS versions and architectures will be in the first supported matrix, especially the minimum Windows and Linux baselines?
- Confirm the proposed one-Go-engine-process-per-open-workspace model in ADR-004 after a process-lifecycle prototype.
- Confirm the exact Rust↔Go transport and bounds in ADR-002 after a real sidecar streaming/approval/recovery spike.
