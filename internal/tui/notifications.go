package tui

import (
	"context"
	"log/slog"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/ubpat16/coder/internal/approval"
)

func (m *Model) notificationCmd(title, message string) tea.Cmd {
	if !m.notificationsEnabled || m.notifier == nil {
		return nil
	}
	sender := m.notifier
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := sender(ctx, title, message); err != nil {
			slog.Warn("desktop notification failed", "title", title, "error", err)
		}
		return notificationDoneMsg{}
	}
}

func (m *Model) approvalNotification(request approval.Request) tea.Cmd {
	switch request.Call.Name {
	case "run_command":
		message := "Coder wants to run a command. Open Coder to review and approve or reject it."
		if request.RiskLevel != "" {
			message = strings.ToUpper(request.RiskLevel) + " RISK: " + request.RiskReason + " Open Coder to review the command."
		}
		return m.notificationCmd("Command review required", message)
	case "ssh_exec":
		return m.notificationCmd(
			"Remote command review required",
			"Coder wants to run a remote command. Open Coder to review it.",
		)
	default:
		return m.notificationCmd(
			"Workspace approval required",
			"Coder is waiting for approval to perform "+request.Call.Name+". Open Coder to review it.",
		)
	}
}

func (m *Model) completionNotification(failed, cancelled bool) tea.Cmd {
	switch {
	case cancelled:
		return m.notificationCmd("Coder stopped", "The current task was interrupted.")
	case failed:
		return m.notificationCmd("Coder needs attention", "The current task stopped before completion. Open Coder to review the error.")
	default:
		return m.notificationCmd("Coder finished", "The agent has finished working on your request.")
	}
}
