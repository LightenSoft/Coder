# ADR-003: Monaco LSP Transport Bridge

- **Status:** Proposed
- **Date:** 2026-12-02
- **Decision owners:** Product owner / Coder technical leadership

## Context

The selected editor is Monaco and the likely language servers (`gopls`, Pyright, TypeScript language server, Kotlin server) are local child processes commonly speaking LSP over stdio. The current monaco-languageclient v11 documentation exposes WebSocket and Worker connection realizations; it does not establish that native Tauri child-process stdio can be passed directly into the client.

## Proposal

Keep LSP process management native and evaluate a narrow bidirectional bridge from the renderer language client to each native LSP stdio process. The bridge must preserve LSP framing and cancellation, scope each server to a workspace and avoid an unauthenticated broad local TCP listener. Choose the transport only after a `gopls` spike on each OS.

## Alternatives

- Use a supported browser/Web Worker language server when a runtime is realistically available (e.g. WASM/JS), but this does not cover all native language servers.
- Use a local WebSocket server bound to loopback with random port and strong per-process capability token; viable if security and origin constraints are validated.
- Implement/maintain a custom Monaco LSP client transport using a supported abstraction; evaluate maintenance cost against monaco-languageclient.

## Validation

Start `gopls`, initialize and sync a real Go file, receive diagnostics/completion, test cancellation/restart, Unicode paths, no unauthenticated port and packaged app restrictions. Repeat before locking dependency versions.
