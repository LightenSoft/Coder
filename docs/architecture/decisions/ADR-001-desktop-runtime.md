# ADR-001: Desktop Runtime and UI Stack

- **Status:** Accepted (product direction)
- **Date:** 2026-12-02
- **Decision owners:** Product owner / Coder technical leadership

## Context

Coder is a local-first Go AI coding agent with a terminal UI. The product direction is a full cross-platform graphical IDE. The existing Go engine and CLI are to be preserved; the user selected full IDE scope and cross-platform strategy.

## Decision

Use Tauri 2 + Rust for the desktop host/native services and React + TypeScript + Vite for the renderer. Use Tailwind CSS, shadcn/ui/Radix, Monaco, xterm.js, Allotment, Zustand and TanStack Query as the planned UI/IDE toolkit.

## Consequences

- Rust owns the privileged desktop boundary, process supervision and OS integrations.
- React owns presentation and transient UI state.
- The Go agent stays independent and provides the agent domain service.
- Cross-platform packaging is possible, but shell/PTY/process/credential and signing behaviour still require per-OS engineering and testing.
- Tauri uses OS webviews; visual and API parity must be tested on each platform.

## Rejected alternatives

- Rewriting the agent engine in Rust/TypeScript: rejected because it duplicates existing working Go domain logic.
- Converting the existing TUI into the only UI: rejected because product scope is a full IDE.
- Electron: not selected; it remains a viable fallback if Tauri platform/webview constraints outweigh its packaging/runtime cost.

## Validation

Before Phase 1 completion, verify Tauri 2 dev/build/package, filesystem dialogs, window behaviour, sidecar launch and security capabilities on macOS, Windows and Linux.
