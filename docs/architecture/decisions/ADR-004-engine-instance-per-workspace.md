# ADR-004: One Go Engine Process per Open Workspace

- **Status:** Proposed
- **Date:** 2026-12-02
- **Decision owners:** Product owner / Coder technical leadership

## Context

The current CLI composition resolves one workspace root, constructs one workspace object and creates workspace-scoped session/planning/Agentic journal state. The agent engine and tool registry are built with that workspace, an approval broker, an activity broker and a session store. There is no current service contract that accepts a workspace ID on every operation and safely multiplexes independent workspaces.

## Recommendation

For the first desktop implementation, run one Go engine sidecar per open workspace context. Tauri remains the application-level supervisor and starts/stops each sidecar as its workspace window is opened/closed. A single Go sidecar must not silently switch its active workspace while it has in-flight work.

## Rationale

- Matches the current one-workspace composition and workspace-hashed session storage model.
- Keeps tool registry and approval/activity state naturally scoped to one workspace.
- Reduces the risk of accidental cross-workspace reads, writes, approvals or session recovery.
- Allows the existing CLI to remain a separate presentation/composition without forcing a large multi-tenant engine refactor.
- Allows a later optimization to pool or multiplex engine processes behind a stable workspace-scoped service interface if measured resource costs justify it.

## Consequences and constraints

- Tauri must supervise multiple child processes if multiple workspace windows are open.
- Each process needs a unique instance ID, workspace identity, bounded logs, crash handling and graceful shutdown.
- The usage database must have an explicit concurrency/ownership strategy if multiple sidecars write to a shared database; do not assume current single-process lifecycle handles this safely.
- Configuration and provider selection need a documented scope: user-wide defaults with workspace-specific overrides, or fully workspace-scoped configuration.
- Workspace identity must be verified by Go; the renderer cannot choose arbitrary filesystem paths without host-side dialog/permission checks.

## Validation before acceptance

1. Start two engine processes for two distinct workspaces.
2. Run independent read-only agent tasks concurrently and verify each process can only use its own workspace tools.
3. Trigger an approval in each process and prove responses cannot cross-resolve.
4. Restart one process during an operation; verify the other workspace is unaffected and uncertain tool outcomes are not replayed.
5. Close and reopen one workspace and verify its session/plan recovery.
6. Measure idle memory and startup cost with one and two engine processes.

## Alternatives

- **One long-lived engine for the whole desktop app with multiple workspace sessions:** not selected initially. It needs explicit workspace/session context propagation and isolation guarantees across the entire tool, session, approval, activity and recovery paths.
- **One engine per user profile, one active workspace at a time:** viable only if the product explicitly limits the app to one open workspace. It is not the recommended full-IDE direction.
