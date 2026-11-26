# TUI Scroll and Rendering Performance

This change removes avoidable full-layout work from scroll events and bounds the
amount of transcript re-rendering caused by streamed model output.

## Changes

- Mouse-wheel events are routed directly to the conversation, plan, or Activity
  viewport based on terminal coordinates. A scroll event no longer runs
  `resizeConversation`, rebuilds the plan pane, or resets conversation content.
- Mouse motion, click, and release events are ignored because the current TUI
  has no pointer-driven interactions. This prevents unused mouse events from
  entering the generic component/layout update path.
- Plan task row offsets are calculated incrementally after measuring the static
  prefix once. Refreshing a plan with `n` tasks is now linear in the number of
  rendered task rows rather than repeatedly joining and measuring every prefix.
- Stream events are collected for at most 33 ms or 128 events, then applied as
  one UI update. Event order is preserved and the scroll-follow state is sampled
  once per batch.

## Validation

Run the full suite:

```bash
make all
```

Run focused scrolling and stream batching tests:

```bash
go test ./internal/tui -run 'Test(ConversationMouseWheel|MouseMotion|ActivityMouseWheel|SplitPlanMouseWheel|PlanPanelMouseWheel|PlanTaskLineOffsets|CollectStreamEvents|HandleStreamEvents)' -count=1
```

Benchmark the worst-case plan viewport refresh at the maximum supported plan
size (256 tasks):

```bash
go test ./internal/tui -run '^$' -bench BenchmarkRefreshPlanViewport256Tasks -benchmem
```
