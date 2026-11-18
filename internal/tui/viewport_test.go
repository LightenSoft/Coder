package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func TestConversationViewportUsesAvailableTerminalHeight(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project", Provider: "lm_studio", Model: "test-model"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	if got, want := lipgloss.Height(m.View().Content), 30; got != want {
		t.Fatalf("rendered view height = %d, want terminal height %d", got, want)
	}
	if m.conversation.Height() < 15 {
		t.Fatalf("conversation viewport height = %d, want it to use most of the terminal", m.conversation.Height())
	}
	if !m.View().AltScreen {
		t.Fatal("TUI view is not using the full-screen alternate buffer")
	}
}

func TestConversationViewportKeepsCompleteTranscriptAndScrollPosition(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project", Provider: "lm_studio", Model: "test-model"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})

	for i := 0; i < 120; i++ {
		m.addLog(fmt.Sprintf("conversation entry %03d", i))
	}

	content := m.conversation.GetContent()
	if !strings.Contains(content, "conversation entry 000") {
		t.Fatal("old conversation entries were discarded from the transcript")
	}
	if !strings.Contains(content, "conversation entry 119") {
		t.Fatal("latest conversation entry is missing from the transcript")
	}
	if !m.conversation.AtBottom() {
		t.Fatal("new conversation output should keep the viewport at the bottom")
	}

	m.conversation.PageUp()
	if m.conversation.AtBottom() {
		t.Fatal("PageUp did not scroll away from the latest conversation output")
	}
	offset := m.conversation.YOffset()
	m.addLog("a later message must not steal the user's scroll position")
	if got := m.conversation.YOffset(); got != offset {
		t.Fatalf("scroll offset after new output = %d, want unchanged offset %d", got, offset)
	}
	if !strings.Contains(m.conversation.GetContent(), "conversation entry 000") {
		t.Fatal("older conversation entries disappeared after new output")
	}
}

func TestConversationViewportFollowsOutputWhenAlreadyAtBottom(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 18})
	for i := 0; i < 80; i++ {
		m.addLog(fmt.Sprintf("line %d", i))
	}

	m.addLog("latest line")
	if !m.conversation.AtBottom() {
		t.Fatal("viewport should follow new output when it was already at the bottom")
	}
	if !strings.Contains(m.conversation.View(), "latest line") {
		t.Fatal("latest output is not visible after following the conversation")
	}
}
