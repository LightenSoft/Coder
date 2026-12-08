# Stitch UI Mapping — Coder TUI Assistant

## Source

Inspected the supplied `Stitch Coder TUI Assistant.zip`, which contains ten HTML screen artifacts under `stitch_coder_tui_assistant_interface/`. This mapping records visible controls/content only; mockups do not define hidden runtime or persistence behaviour.

## Screen mapping

| # | Stitch screen | Visible content/actions | Full IDE destination | Preserve / open questions |
|---:|---|---|---|---|
| 1 | Main Dashboard | Brand/model/session/workspace header; conversation stream; transient agent thinking; running tool state/output; recommendation/implementation plan; approvals; activity side panel and prompt composer. | Main workspace shell: editor center, agent conversation/right panel, explorer/rail, activity/plan subviews. | Preserve live narration distinction, tool lifecycle, visible run counts and workspace/model context. Need decide default panel layout and whether conversation can be detached. |
| 2 | Narrow Mode Plan Overlay | Keyboard hints (Ctrl+P/Esc), objective, recommendation summary, accept/reject/suggest actions, task list/progress. | Responsive plan drawer or modal over editor/agent workspace. | Actions must call engine workflow; ensure focus return and platform-aware shortcut (Cmd/Ctrl). |
| 3 | Approval Modal | Awaiting approval, risk level/reason, tool/call identity, structured JSON args, approve once/reject/detail toggle. | Contextual approval queue/modal, also visible in activity timeline. | Backend validates approval ID; render tool name, args, cwd and risk; never assume a modal click alone grants permission. |
| 4 | Planning Decision | Recommendation proposal, alternatives/impact, accept/suggest/reject choices. | Dedicated recommendation review card/panel in agent workspace. | Preserve one-at-a-time decision flow and amendment path. Exact recommendation lifecycle comes from Go planning store, not mockup. |
| 5 | Cost Explorer | Daily USD trend, model and provider distribution, input/cache/output tokens, pricing/cost rows. | Cost Explorer tool view with filters and CSV/export action where backend supports it. | Reuse Go cost service and usage DB; distinguish unpriced from $0.00. |
| 6 | Execution Overlay | Running command, output/progress, PgUp/PgDn/CtrlHome/CtrlEnd navigation, Enter/Esc dismiss, Ctrl+C interrupt. | Bottom panel terminal/output/run view; optionally a focused command-output viewer. | Agent non-interactive commands remain Go tools; user shell PTY stays separate. Cancellation and dismiss must not be conflated. |
| 7 | Help Overlay | Shortcuts, panel navigation, approval/planning actions, activity drawer, `/cost`, `/plan`, `/model`, `/continue`, `/new`. | Command palette, keyboard shortcut reference and command help. | Existing CLI slash commands should remain available in CLI; desktop commands should map to named actions and be context-aware. |
| 8 | Session Recovery | Persisted session metadata/model/workspace/last prompt/plan progress; `/continue`, `/new`, `/sessions`. | Session switcher and recovery/reconciliation view. | Keep durable harness journal authoritative; show uncertain tool outcomes explicitly; no replay. |
| 9 | Empty State | Current workspace/model, no active plan/chat, composer, quick commands/task suggestions. | Welcome workspace or empty agent pane. | Don't fabricate recent projects/models; show workspace selection and provider readiness. |
| 10 | Mobile/Narrow Variant | Compact session/plan status, streaming content, tool activity, prompt composer. | Narrow-window responsive mode, not a mobile app commitment. | Cross-platform desktop window layouts; test responsive pane collapse without losing context. |

## Shared interaction requirements

- Every visible action maps to a typed command with pending, success and failure states.
- Agent events appear in the activity panel without blocking editor typing.
- Plan decisions and approvals are backend-confirmed before UI state changes to accepted/rejected.
- Tool output and activity lists are bounded/virtualized.
- Modal overlays preserve focus and keyboard navigation.
- Session recovery clearly distinguishes logical session from durable run/checkpoint.
- Cost views use persisted provider usage and pricing status; unknown pricing is not displayed as zero.

## Full IDE additions not shown by these ten screens

File explorer, tabbed/split editor, Monaco diagnostics/completion/navigation, user PTY terminal, Git source control, LSP process management, DAP debugger, global workspace search, settings, extension management and native file dialogs are new product scope. They should be designed as IDE features, not inferred from the TUI screens.
