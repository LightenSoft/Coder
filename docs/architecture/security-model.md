# Security Model

## Current verified controls

- Built-in workspace file tools use `workspace.Resolve` to reject traversal and symlink escape (`internal/workspace/workspace.go:33-75`). File writes use atomic replacement (`internal/tools/operations.go:332-362`).
- File mutation tools require per-operation approval unless a separate, explicit `auto_approve_file_mutations` setting is enabled (`internal/tools/registry.go:154-205,304-313`).
- Agent shell calls are evaluated by `commandsafety` and a strict/balanced/trusted policy; high-risk commands are blocked and other commands use approval as configured (`internal/tools/registry.go:223-281`).
- SSH always uses the system OpenSSH config and requires explicit approval (`internal/tools/registry.go:206-219`).
- Plan gates prevent workspace mutations before the user approves the final plan or while the plan is paused (`internal/tools/registry.go:315-345`).
- `docs/SECURITY.md:23-29` explicitly states that approval is not sandboxing; approved commands run as the current OS user and may access any resource that user can access.
- OTel privacy defaults exclude prompts, responses, reasoning, tool args/results, source content, workspace paths and credentials; opaque IDs/provider metadata can remain (`docs/OBSERVABILITY.md:76-85`).

## Desktop threat boundaries

| Boundary | Threat | Required control |
|---|---|---|
| WebView → Tauri | Renderer invokes privileged command or arbitrary executable | Minimal capabilities, narrow typed commands, no generic shell invoke, strict CSP/navigation policy |
| Rust → Go engine | Malformed/replayed requests or stdout protocol injection | Versioned schema validation, message bounds, correlation IDs, single writer, stderr-only logs |
| UI → approval | UI fabricates accepted state | Go validates pending approval ID + tool-call/session/run binding and one-shot resolution |
| Agent → filesystem | Path traversal/symlink race | Preserve workspace guards; revalidate immediately before operation; treat shell as unrestricted user privilege |
| Agent → shell | Dangerous commands or shell grammar confusion | Existing deterministic policy remains Go-authoritative; explicit platform-specific policy before PowerShell/Windows support |
| User PTY → OS | Terminal runs arbitrary user commands | Explicit user-created terminal, visible cwd/process identity, clear close/kill semantics; never conflate with agent approval |
| Workspace → helper process | Malicious project config launches executables | Do not auto-run task hooks/servers/debug adapters without explicit trust/config policy; executable path and args reviewed |
| Engine → model provider | Sensitive prompt/code sent to external endpoint | Show provider/endpoint context, preserve existing config warnings, protect keys and allow local-only policy if required |
| Logs/telemetry | Secret/code disclosure | Redaction, safe error DTOs, privacy-reviewed telemetry attributes, no protocol dump by default |

## Tauri hardening

- Define per-window capabilities and explicitly enumerate commands.
- Limit `shell:allow-spawn` to the bundled engine binary and approved helper classes; do not grant unrestricted shell execution.
- Use a restrictive Content Security Policy and allow only required asset/connect sources.
- Block untrusted navigation and window-opening from the application WebView.
- Validate all IPC payloads in Rust and Go; renderer type safety is not a security boundary.
- Do not expose arbitrary filesystem paths or process args through a generic invoke API.
- Review plugin permissions when adding plugins and test packaged builds, not only dev mode.

Tauri sidecar docs require declaring the binary in `bundle.externalBin` and allowing the matching sidecar through an explicit Shell plugin capability: [Tauri sidecars](https://v2.tauri.app/develop/sidecar/).

## Secrets

Use native credential storage and keep secret values out of React state, persisted preferences, logs, crash reports, command arguments and issue content. If the Go engine needs a key, pass through an in-memory native channel or the narrowest supported secret injection mechanism; evaluate whether environment inheritance could leak to agent-launched child processes. API key variable names are not secrets; values are.

## File-write conflict controls

Use operation IDs and content versions for agent-origin changes. If an editor model is dirty, do not reload it automatically when an external file event arrives. Present a conflict resolution path (compare disk vs buffer, save-as/copy, reload only after explicit choice). Atomic file replacement does not solve editor lost-update races.

## Open decisions

- Should the product offer a sandboxed execution mode later (OS sandbox/container), separate from current approval semantics?
- What trust policy governs LSP, build/task files, debug adapters, MCP-like extensions or project-provided tools?
- How should Linux systems without Secret Service persist provider credentials?
- Is the default PTY lifetime tied to workspace or application? How are orphaned child processes recovered?
- How is terminal environment inheritance constrained without breaking developer toolchains?
