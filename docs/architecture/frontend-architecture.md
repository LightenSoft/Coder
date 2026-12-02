# Frontend Architecture

## Status

Proposed for the future `desktop/` React application. No frontend code/package existed in the audited source archive.

## Technology direction

- React + strict TypeScript; Vite.
- Tailwind CSS and shadcn/ui/Radix primitives.
- Lucide icons and Motion for restrained UI transitions.
- Zustand for ephemeral UI state; TanStack Query for request-backed/cacheable state.
- Monaco Editor for code editing; Allotment for dockable/resizable splits.
- xterm.js for terminal rendering.
- Monaco language-client integration subject to a tested LSP transport prototype.

At the time of this audit, `monaco-languageclient` 11.0.2 aligned with Monaco 0.56 / VS Code 1.138 and requires Node.js >=22. Version 11 connection setup uses WebSocket or Web Worker realization; this is a key constraint for integrating native stdio LSP processes from a Tauri app. Recheck the compatibility table at dependency selection time: [versions and history](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/versions-and-history.md), [connection configuration](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/guides/configuration.md), [installation requirements](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/installation.md).

## Feature-oriented structure

```text
desktop/src/
  app/                 # App shell, startup, providers and routes
  features/
    workspace/         # Workspace switching and recents
    explorer/          # Tree and file operations
    editor/            # Monaco, tabs, groups, diffs and dirty state
    agent/             # Conversation, composer and model selection
    planning/          # Recommendations, plan and amendments
    approvals/         # Pending approval queue and details
    activity/          # Run/tool event timeline
    terminal/          # xterm rendering and PTY sessions
    debugger/          # DAP UI and debug session state
    source-control/    # Git status, diffs and operations
    cost-explorer/     # Usage and pricing reports
    sessions/          # Session restore/recovery
    search/            # Workspace search and quick open
    settings/          # Preferences and provider configuration
  components/
    layout/            # Activity bar, panels, split hosts
    navigation/        # Command palette and shortcuts
    ui/                # Shared primitives only
  services/            # Typed adapters to Tauri/engine contracts
  stores/              # UI-only Zustand stores
  contracts/           # Versioned JSON schemas/types
  hooks/
  lib/
  styles/
```

## State ownership

| State | Authority | Frontend treatment |
|---|---|---|
| Session, plan, approval, agent operation, usage/cost records | Go engine | TanStack Query snapshots + streamed invalidation/patch events |
| Active tab, selected editor group, panel sizes/visibility, command palette, focus | React | Zustand |
| Open document buffer, cursor, undo stack, dirty flag | Monaco/editor model | Editor-owned model; synchronize through document service |
| Workspace paths/filesystem events | Rust filesystem service + Go workspace rules | Query/watch snapshots; never treat renderer input as trust boundary |
| Terminal process/session state | Rust PTY manager | UI mirrors session IDs and output; process state stays native |
| LSP/DAP process and protocol state | Native service manager | UI renders typed diagnostics/debug state |

Do not duplicate Go business truth into a parallel Zustand store. Use normalized identifiers, query caching and subscriptions. Reconcile on reconnect using engine snapshots, not optimistic assumptions.

## Layout

Principal regions:

1. Activity bar.
2. Explorer/search/source-control sidebar.
3. Editor group(s), flexible.
4. Agent workspace (conversation, plan, activity, approvals).
5. Bottom panel (terminal, problems, output, debug console).

Persist panel dimensions and visibility, but keep each view independent from component mount lifecycle. Resizing should not remount Monaco or terminate terminal processes.

## Editor correctness

- Canonical document identity is a normalized workspace URI/path.
- Every buffer tracks content version, saved disk version and dirty status.
- External file watch events are debounced and compared to saved state.
- If clean, reload/update the model; if dirty, present conflict/merge choices and preserve the user's buffer.
- Agent file mutations must emit change events; don't close/recreate open editor models as a shortcut.
- Large files and logs need explicit limits or virtualization.

## Accessibility and keyboard model

Provide keyboard-first workflows; use platform-aware Meta/Ctrl mappings. Focus must return to the invoking surface after modal approval or plan overlay dismissal. Shortcuts must not interfere with Monaco, terminal applications or OS-level combinations. Provide accessible labels and visible focus states.

## Performance rules

- Isolate high-frequency stream updates from the entire app root.
- Coalesce streamed token/output events and batch UI paint without delaying critical approvals.
- Virtualize activity/session/file lists.
- Avoid remounting Monaco when tabs or sidebars change.
- Terminal output uses bounded queues and xterm write flow control.
- Measure launch time, idle memory, large workspace explorer and long agent sessions before optimizing.
