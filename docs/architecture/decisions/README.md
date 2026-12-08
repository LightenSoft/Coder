# Architecture Decision Records

ADRs capture decisions that materially affect architecture. Status values: `Proposed`, `Accepted`, `Rejected`, `Superseded`, `Deprecated`.

- Accepted means the owner explicitly approved the choice; it does not imply implementation is complete.
- Proposed means technically recommended but awaiting owner approval or prototype validation.
- Rejected/Superseded/Deprecated records remain for historical context; do not delete them to rewrite history.

Current records:

- [ADR-001 — Desktop Runtime and UI Stack](ADR-001-desktop-runtime.md) — Accepted product direction.
- [ADR-002 — Go Engine Sidecar and Local IPC](ADR-002-engine-process-and-ipc.md) — Proposed.
- [ADR-003 — Monaco LSP Transport Bridge](ADR-003-lsp-transport-bridge.md) — Proposed.
- [ADR-004 — One Go Engine Process per Open Workspace](ADR-004-engine-instance-per-workspace.md) — Proposed recommendation; validate before acceptance.
