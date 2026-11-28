package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
)

func TestThemeSelectionSupportsAutoDarkAndLight(t *testing.T) {
	for _, name := range []string{"auto", "dark", "light"} {
		t.Run(name, func(t *testing.T) {
			if _, err := newTheme(name); err != nil {
				t.Fatalf("newTheme(%q) error = %v", name, err)
			}
		})
	}
	if _, err := newTheme("neon"); err == nil {
		t.Fatal("newTheme accepted an unsupported theme")
	}
}

func TestIdleViewUsesFocusedComposerAndContextualFooter(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project", Provider: "lm_studio", Model: "test-model", Theme: "dark"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	view := m.View().Content
	for _, want := range []string{"CODER", "Ask Coder", "Ctrl+S send", "Ctrl+T activity"} {
		if !plainContains(view, want) {
			t.Fatalf("idle view does not contain %q:\n%s", want, view)
		}
	}
}

func TestApprovalViewSummarizesOperationAndActions(t *testing.T) {
	m := New(Options{Theme: "dark"})
	m.pending = &approval.Request{
		Call:      agentic.ToolUse{Name: "run_command", Input: map[string]any{"command": "go test ./..."}},
		RiskLevel: "medium", RiskReason: "Build and test commands can execute project code.",
	}
	view := m.approvalView()
	for _, want := range []string{"Approval required", "Run command", "MEDIUM RISK", "Build and test commands can execute project code.", "Approve once", "Reject"} {
		if !plainContains(view, want) {
			t.Fatalf("approval view does not contain %q:\n%s", want, view)
		}
	}
	if strings.Contains(ansi.Strip(view), "  |  ") {
		t.Fatalf("approval actions contain the unwanted extra button spacing:\n%s", view)
	}
}

func TestHelpOverlayCanBeToggledFromTheKeyboard(t *testing.T) {
	m := New(Options{Theme: "dark"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(tea.KeyPressMsg{Code: tea.KeyF1})
	if !plainContains(m.View().Content, "Keyboard shortcuts") {
		t.Fatal("F1 did not reveal the keyboard help overlay")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF1})
	if plainContains(m.View().Content, "Keyboard shortcuts") {
		t.Fatal("F1 did not hide the keyboard help overlay")
	}
}

func plainContains(value, want string) bool {
	return strings.Contains(ansi.Strip(value), want)
}
