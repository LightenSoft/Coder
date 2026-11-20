# Patch 011 — History Integrity and Desktop Notifications

## Changes

- Wrap the existing Agentic history processors so the most recent non-empty user request is restored if summarization or sliding-window processing removes it.
- Restore the latest original turn suffix in chronological order and avoid duplicating an already-retained suffix.
- Remove dangling assistant tool calls and orphaned tool results from processed provider history.
- Add optional native desktop notifications for command review, remote command review, workspace mutation approval, and agent turn completion/failure/cancellation.
- Enable notifications by default; set `[tui].notifications = false` to disable them.
- Support macOS (`osascript`), Linux (`notify-send`) and Windows (PowerShell toast notifications) without a paid notification service or new Go module dependency.

## Notes

Notifications are best-effort. A missing desktop notification utility is logged and does not fail or interrupt an agent run. Notification text is intentionally brief and does not include the command or file contents requiring approval.

History integrity applies to the provider-facing processed messages only. Agentic's internal execution history remains complete; the wrapper preserves the latest actual user request and complete tool call/result pairs before the provider request.
