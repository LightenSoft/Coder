package tui

import (
	"fmt"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func TestConversationMouseWheelDoesNotTriggerLayoutResize(t *testing.T) {
	m := New(Options{Workspace: "/workspace/mouse-scroll"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for index := 0; index < 120; index++ {
		m.addLog(fmt.Sprintf("conversation row %03d", index))
	}

	// Make the viewport width intentionally differ from the layout width. A
	// scroll event should update only its offset, not run the expensive layout
	// pass that resets viewport dimensions and rebuilds all panel content.
	m.conversation.SetWidth(77)
	beforeOffset := m.conversation.YOffset()
	top := lipgloss.Height(m.headerView())
	m.Update(tea.MouseWheelMsg{X: 10, Y: top + 2, Button: tea.MouseWheelUp})

	if m.conversation.YOffset() >= beforeOffset {
		t.Fatalf("mouse wheel did not scroll the conversation viewport upward: offset %d -> %d", beforeOffset, m.conversation.YOffset())
	}
	if got := m.conversation.Width(); got != 77 {
		t.Fatalf("conversation width after wheel scroll = %d, want unchanged width 77", got)
	}
}

func TestMouseMotionDoesNotTriggerLayoutRecalculation(t *testing.T) {
	m := New(Options{Workspace: "/workspace/mouse-scroll"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.conversation.SetWidth(77)

	m.Update(tea.MouseMotionMsg{})
	if got := m.conversation.Width(); got != 77 {
		t.Fatalf("conversation width after ignored mouse motion = %d, want 77", got)
	}
}

func TestActivityMouseWheelRoutesToActivityViewport(t *testing.T) {
	m := New(Options{Workspace: "/workspace/mouse-scroll"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for index := 0; index < 30; index++ {
		m.activities = append(m.activities, ToolActivity{
			ID: fmt.Sprintf("call-%03d", index), Name: "inspect", Status: ToolActivityCompleted,
		})
	}
	m.activityOpen = true
	m.refreshActivityViewport(true)
	m.resizeConversation()
	if m.activityViewport.TotalLineCount() <= m.activityViewport.Height() {
		t.Fatalf("activity content has %d rows for viewport height %d; expected scrolling", m.activityViewport.TotalLineCount(), m.activityViewport.Height())
	}

	activityTop := m.height - lipgloss.Height(m.activityView())
	bodyTop := activityTop + lipgloss.Height(m.activityHeaderView())
	beforeOffset := m.activityViewport.YOffset()
	m.activityViewport.SetWidth(75)
	m.Update(tea.MouseWheelMsg{X: 10, Y: bodyTop + 1, Button: tea.MouseWheelUp})
	if m.activityViewport.Width() != 75 {
		t.Fatalf("activity viewport width after wheel scroll = %d, want unchanged width 75", m.activityViewport.Width())
	}
	if m.activityViewport.YOffset() >= beforeOffset {
		t.Fatalf("mouse wheel over the activity body changed offset %d -> %d; expected upward scrolling", beforeOffset, m.activityViewport.YOffset())
	}
}

func TestSplitPlanMouseWheelScrollsConversationWithoutReflow(t *testing.T) {
	m, _, _, _ := newPlanPanelModel(t)
	for index := 0; index < 120; index++ {
		m.addLog(fmt.Sprintf("split conversation row %03d", index))
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	if !m.planVisibleInSplit() {
		t.Fatal("expected active plan to be visible beside the conversation")
	}

	beforeOffset := m.conversation.YOffset()
	m.conversation.SetWidth(71)
	top := lipgloss.Height(m.headerView())
	m.Update(tea.MouseWheelMsg{X: 2, Y: top + 2, Button: tea.MouseWheelUp})

	if m.conversation.YOffset() >= beforeOffset {
		t.Fatalf("wheel over split conversation did not scroll upward: offset %d -> %d", beforeOffset, m.conversation.YOffset())
	}
	if got := m.conversation.Width(); got != 71 {
		t.Fatalf("conversation width after split-pane wheel scroll = %d, want unchanged width 71", got)
	}
}
