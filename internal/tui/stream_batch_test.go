package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
)

func TestCollectStreamEventsBatchesUntilChannelCloses(t *testing.T) {
	events := make(chan agentic.StreamEvent, 3)
	events <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "first"}
	events <- agentic.StreamEvent{Type: agentic.StreamEventThinkingDelta, Delta: "thought"}
	events <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "last"}
	close(events)

	got := collectStreamEvents(events, time.Second, 128)
	if got.open {
		t.Fatal("batch should report a closed event stream")
	}
	if len(got.events) != 3 {
		t.Fatalf("batched events = %d, want 3", len(got.events))
	}
	if got.events[0].Delta != "first" || got.events[1].Delta != "thought" || got.events[2].Delta != "last" {
		t.Fatalf("event order was not preserved: %#v", got.events)
	}
}

func TestCollectStreamEventsHonorsBatchLimit(t *testing.T) {
	events := make(chan agentic.StreamEvent, 3)
	for _, delta := range []string{"one", "two", "three"} {
		events <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: delta}
	}
	close(events)

	first := collectStreamEvents(events, time.Second, 2)
	if !first.open || len(first.events) != 2 {
		t.Fatalf("first batch = (%d events, open=%t), want (2, true)", len(first.events), first.open)
	}
	second := collectStreamEvents(events, time.Second, 2)
	if second.open || len(second.events) != 1 || second.events[0].Delta != "three" {
		t.Fatalf("second batch = (%#v, open=%t), want final 'three' event and closed stream", second.events, second.open)
	}
}

func TestHandleStreamEventsPreservesVisibleContentAndOrder(t *testing.T) {
	m := New(Options{Workspace: "/workspace/stream-batch"})

	m.handleStreamEvents([]agentic.StreamEvent{
		{Type: agentic.StreamEventTextDelta, Delta: "Progress narration."},
		{Type: agentic.StreamEventThinkingDelta, Delta: "Internal thought."},
		{Type: agentic.StreamEventTextDelta, Delta: "Final visible answer."},
	})

	visible := ansi.Strip(m.conversation.GetContent())
	for _, want := range []string{"Progress narration.", "Internal thought.", "Final visible answer."} {
		if !strings.Contains(visible, want) {
			t.Fatalf("batched stream content is missing %q:\n%s", want, visible)
		}
	}
	if strings.Index(visible, "Progress narration.") > strings.Index(visible, "Internal thought.") ||
		strings.Index(visible, "Internal thought.") > strings.Index(visible, "Final visible answer.") {
		t.Fatalf("batched stream content order changed:\n%s", visible)
	}

	if m.deferUIUpdates || m.conversationSyncPending || m.layoutPending {
		t.Fatalf("deferred update flags were not cleared: defer=%t sync=%t layout=%t", m.deferUIUpdates, m.conversationSyncPending, m.layoutPending)
	}
}

func TestHandleStreamEventsFlushesPendingLayoutOnce(t *testing.T) {
	m := New(Options{Workspace: "/workspace/stream-batch"})
	m.width, m.height = 100, 30
	m.conversation.SetWidth(80)
	m.conversation.SetHeight(12)

	m.handleStreamEvents([]agentic.StreamEvent{
		{Type: agentic.StreamEventTextDelta, Delta: "Before tool."},
		{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-1", Name: "inspect"}},
		{Type: agentic.StreamEventTextDelta, Delta: "After tool."},
	})

	if m.deferUIUpdates || m.layoutPending || m.conversationSyncPending {
		t.Fatal("stream batch left deferred UI work pending")
	}
	if !strings.Contains(m.conversation.GetContent(), "After tool.") {
		t.Fatal("layout flush did not publish the last text delta")
	}
}
