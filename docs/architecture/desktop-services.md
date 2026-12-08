# Desktop Native Services

## Status

Proposed Rust/Tauri service boundary. No Rust files or Tauri configuration exist in the audited project snapshot.

## Service inventory

| Service | Responsibilities | Must not do |
|---|---|---|
| `EngineSupervisor` | Resolve bundled engine, launch, handshake, monitor stderr/exit, restart/reconcile, shutdown. | Reimplement agent domain logic or accept arbitrary executable paths from renderer. |
| `EngineTransport` | JSON-RPC writer/reader, IDs, pending requests, event routing, version handling, bounded message queues. | Mix logs into stdout protocol or silently drop critical approval/recovery events. |
| `WorkspaceService` | Native folder dialogs, allowed workspace roots, file metadata/watch events, file identity. | Replace Go workspace guard for agent tools or overwrite dirty editor buffers. |
| `TerminalService` | Create PTY, write input, resize, signal, terminate, enumerate and detach terminal sessions. | Route terminal keystrokes through the Go agent's approval broker. |
| `LanguageServerManager` | Discover configured server executable, spawn per workspace/language, pipe LSP stream, restart and stop. | Trust workspace content as a server executable or leak unrelated workspace env/secrets. |
| `DebugAdapterManager` | Spawn and manage DAP adapters, route framed protocol streams, dispose sessions. | Allow renderer to choose arbitrary adapter path/arguments without validated config/consent. |
| `GitService` | Execute Git CLI with explicit args and selected workspace; expose status/diff/stage/commit/branch/history. | Build shell command strings or bypass explicit user intent for writes/commits. |
| `CredentialService` | Read/write secrets using platform credential APIs. | Return API key contents to React or write secrets into UI settings/logs. |
| `WindowService` | Window lifecycle, native menus, notifications and platform integration. | Expand Tauri capabilities for convenience without review. |

## PTY and xterm boundary

xterm.js is a frontend terminal emulator, not a shell or PTY; it needs a process-backed backend. The official project describes the data loop as PTY output→`terminal.write` and `terminal.onData`→PTY input: [xterm.js project](https://github.com/xtermjs/xterm.js/). `portable-pty` 0.9.0 offers a cross-platform Rust PTY abstraction, but its Windows behaviour, console hosting, process groups, resize, signal semantics and shell support must be tested on each target: [portable-pty docs](https://docs.rs/portable-pty/0.9.0/portable_pty/).

Recommended API shapes (proposed):

- `terminal.create({workspace_id, shell_profile_id, cwd, rows, cols}) → terminal_id`
- `terminal.write({terminal_id, data})`
- `terminal.resize({terminal_id, rows, cols})`
- `terminal.signal({terminal_id, signal})`
- `terminal.close({terminal_id, reason})`
- events `terminal.output`, `terminal.exited`, `terminal.error`

PTY output is arbitrary byte data; decide encoding, flow control and reconnection semantics. Do not assume every output chunk ends on a UTF-8 boundary. Respect terminal backpressure and bounded memory.

## Shell profiles

Discover shells by OS and user configuration:

- macOS: default login shell and optional installed shells (zsh, bash, fish).
- Linux: passwd/login shell and common shells (bash, zsh, fish), with fallback.
- Windows: PowerShell 7, Windows PowerShell and cmd.exe; optional WSL only if explicitly configured.

The interactive terminal and agent `run_command` have distinct execution/security contracts. The current agent safety evaluator is Bash-specific; do not present a terminal shell selector as solving the agent command portability issue.

## Filesystem and editor reconciliation

Native file-watch service emits normalized path, event kind, file identity where available, modification time and size. Frontend compares disk version with Monaco model version. Agent-origin file events should be correlated to operation IDs so Coder can display “changed by agent” without suppressing conflict detection. Handle atomic rename replacement, case-insensitive filesystems, symlink changes and event coalescing.

## Credentials and environment

Use platform credential vaults (Keychain, Windows Credential Manager, Linux Secret Service where available) behind a Rust abstraction. Define clear fallback if a Linux Secret Service is unavailable. The Go engine should receive secrets through an in-memory channel or inherited protected environment only where strictly required; never place secret values in command-line arguments or renderer IPC logs.
