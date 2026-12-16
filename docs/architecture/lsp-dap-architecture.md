# LSP and DAP Architecture

## Status

Proposed, with one important integration risk identified: `monaco-languageclient` v11's documented connection realizations are WebSocket and Web Worker, while desktop language servers commonly expose stdio streams. Prototype the bridge before committing to the selected library/version.

## LSP model

Language Server Protocol standardizes editor↔language-server features such as completion, go-to-definition and references over JSON-RPC. Current published specification is LSP 3.18: [official LSP site](https://microsoft.github.io/language-server-protocol/).

Proposed runtime:

```mermaid
flowchart LR
  Monaco[Monaco Editor] <--> Client[Monaco Language Client]
  Client <--> Bridge[Transport Bridge]
  Bridge <--> Native[Native LanguageServerManager]
  Native <--> Server[gopls / Pyright / TS LS / Kotlin LS]
```

- Monaco owns editor models and cursor/document versions.
- Language client adapts editor events into LSP requests/notifications.
- Rust owns executable discovery, process permissions, cwd/environment, start/stop and stdio pipes.
- A tested bridge adapts browser-facing transport to child-process LSP stream transport.
- The LSP manager scopes servers to workspace/project and prevents cross-workspace URI leakage.

**Version pin deliberately unresolved (checked 2026-12-02).** The npm package page lists `monaco-languageclient` 11.0.3 as published about a month ago, and the TypeFox repository overview lists 11.0.3 with a 2026-10-15 release date and alignment to Monaco 0.57.0 / VS Code 1.138.0. However, the repository's compatibility table labels the 11.0.3 row `unreleased`, while its README still names 11.0.2 as the current released version. Treat this as upstream documentation drift: do not pin a version from this audit alone. Resolve it during the frontend dependency spike by checking the package tarball, changelog, compatibility table and a clean Vite/Monaco build. The v11 connection API documents WebSocket and Web Worker realizations; this is not evidence that a native stdio bridge is already provided. References: [npm package](https://www.npmjs.com/package/monaco-languageclient), [TypeFox project overview](https://github.com/TypeFox/monaco-languageclient), [compatibility table](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/versions-and-history.md), [configuration](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/guides/configuration.md), [installation](https://github.com/TypeFox/monaco-languageclient/blob/main/docs/installation.md).

### LSP transport spike acceptance

- Start a local real server (`gopls`) as a child process.
- Bridge bidirectional LSP Content-Length framing without JSON-lines conversion.
- Support initialize/initialized/shutdown/exit.
- Support textDocument/didOpen/didChange/didClose and workspace folders.
- Receive diagnostics and completion with cancellation.
- Handle workspace URI encoding, spaces and Unicode paths.
- Stop/restart server cleanly and reject output after shutdown.
- Prove no unauthenticated local TCP port or permissive CORS surface is introduced if WebSocket bridge is chosen.

### Initial language sequence

1. Go — `gopls` (best first end-to-end validation).
2. Python — Pyright (validate venv/interpreter resolution and workspace config).
3. JavaScript/TypeScript — TypeScript language server (Node runtime and workspace package resolution).
4. Kotlin — Kotlin language server (JDK/Gradle/project import and memory constraints need separate assessment).

Don't promise equal language feature parity on day one. Define install/discovery/version UX and report missing servers as unavailable rather than silently falling back to syntax highlighting.

## DAP model

DAP is the JSON-based protocol between a development tool/IDE and a debug adapter; the official published spec is 1.71.0: [Debug Adapter Protocol](https://microsoft.github.io/debug-adapter-protocol/).

Proposed topology:

```mermaid
flowchart LR
  UI[Debugger UI] <--> Client[DAP Client]
  Client <--> Bridge[Framed stream bridge]
  Bridge <--> Native[DebugAdapterManager]
  Native <--> Adapter[Delve / debugpy / js-debug / JVM adapter]
```

Use Content-Length framing and one adapter process per debug session. Rust manages process lifecycle; UI consumes typed events. Define launch vs attach configuration, cwd/env, adapter executable discovery, source mapping, breakpoint lifecycle, disconnect/terminate and child cleanup.

Initial adapters:

- Go: Delve (`dlv dap`).
- Python: debugpy adapter.
- JavaScript/TypeScript: js-debug.
- Kotlin/JVM: select a DAP-capable JVM adapter only after a compatibility spike; do not assume an arbitrary JVM debugger automatically speaks DAP.

### DAP acceptance tests

Real project tests must cover launch, attach where supported, set/verify breakpoint, configurationDone, stopped event, stackTrace, scopes/variables, step over/in/out, continue, exception/termination and disconnect. Include path normalization and Windows path case/drive handling. Ensure debugger stdout is not contaminated by logs.

## Relationship to Coder IPC

Coder's engine IPC may use NDJSON, but LSP and DAP are separate protocols with Content-Length framed JSON-RPC messages. They must have independent parsers, request ID spaces and lifecycle managers. Do not pass raw LSP/DAP bytes through the agent IPC parser.
