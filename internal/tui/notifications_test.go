package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
)

func TestCommandApprovalTriggersDesktopNotification(t *testing.T) {
	var gotTitle, gotBody string
	m := New(Options{
		NotificationsEnabled: true,
		Notify: func(_ context.Context, title, body string) error {
			gotTitle, gotBody = title, body
			return nil
		},
	})
	cmd := m.approvalNotification(approval.Request{
		Call:      agentic.ToolUse{ID: "call-1", Name: "run_command", Input: map[string]any{"command": "go test ./..."}},
		RiskLevel: "medium", RiskReason: "Build and test commands can execute project code.",
	})
	if cmd == nil {
		t.Fatal("approval notification command is nil")
	}
	if _, ok := cmd().(notificationDoneMsg); !ok {
		t.Fatal("approval notification returned an unexpected message")
	}
	if gotTitle != "Command review required" {
		t.Fatalf("notification title = %q", gotTitle)
	}
	if gotBody == "" || gotBody == "go test ./..." {
		t.Fatalf("notification body should be informative without exposing command text: %q", gotBody)
	}
	if !strings.Contains(gotBody, "MEDIUM RISK") || !strings.Contains(gotBody, "Build and test commands") {
		t.Fatalf("notification body omitted command risk assessment: %q", gotBody)
	}
}

func TestFileApprovalUsesWorkspaceReviewNotification(t *testing.T) {
	var gotTitle string
	m := New(Options{
		NotificationsEnabled: true,
		Notify: func(_ context.Context, title, _ string) error {
			gotTitle = title
			return nil
		},
	})
	cmd := m.approvalNotification(approval.Request{Call: agentic.ToolUse{ID: "call-2", Name: "write_file"}})
	if cmd == nil {
		t.Fatal("file approval notification command is nil")
	}
	cmd()
	if gotTitle != "Workspace approval required" {
		t.Fatalf("notification title = %q", gotTitle)
	}
}

func TestTurnCompletionTriggersDesktopNotification(t *testing.T) {
	var gotTitle string
	m := New(Options{
		NotificationsEnabled: true,
		Notify: func(_ context.Context, title, _ string) error {
			gotTitle = title
			return nil
		},
	})
	m.started = time.Now()
	cmd := m.finishTurn()
	if cmd == nil {
		t.Fatal("turn completion notification command is nil")
	}
	cmd()
	if gotTitle != "Coder finished" {
		t.Fatalf("completion notification title = %q", gotTitle)
	}
}

func TestFailedAndCancelledTurnsUseAttentionNotifications(t *testing.T) {
	for _, tc := range []struct {
		name      string
		failed    bool
		cancelled bool
		wantTitle string
	}{
		{name: "failed", failed: true, wantTitle: "Coder needs attention"},
		{name: "cancelled", cancelled: true, wantTitle: "Coder stopped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotTitle string
			m := New(Options{
				NotificationsEnabled: true,
				Notify: func(_ context.Context, title, _ string) error {
					gotTitle = title
					return nil
				},
			})
			m.started = time.Now()
			m.turnFailed = tc.failed
			m.turnCancelled = tc.cancelled
			cmd := m.finishTurn()
			if cmd == nil {
				t.Fatal("terminal turn notification command is nil")
			}
			cmd()
			if gotTitle != tc.wantTitle {
				t.Fatalf("notification title = %q, want %q", gotTitle, tc.wantTitle)
			}
		})
	}
}

func TestDesktopNotificationsCanBeDisabled(t *testing.T) {
	called := false
	m := New(Options{
		NotificationsEnabled: false,
		Notify: func(context.Context, string, string) error {
			called = true
			return nil
		},
	})
	if cmd := m.notificationCmd("Coder finished", "Done"); cmd != nil {
		t.Fatal("notification command should be nil when notifications are disabled")
	}
	if called {
		t.Fatal("notification sender was called while notifications are disabled")
	}
}
