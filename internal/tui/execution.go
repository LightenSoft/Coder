package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
)

const maxExecutionViewerBytes = 128 * 1024

type executionSession struct {
	callID    string
	name      string
	command   string
	output    strings.Builder
	status    ToolActivityStatus
	startedAt time.Time
	finished  time.Time
	err       string
	truncated bool
}

func isCommandExecution(name string) bool {
	return name == "run_command" || name == "ssh_exec"
}

func commandDescription(call agentic.ToolUse) string {
	if call.Name == "run_command" {
		command, _ := call.Input["command"].(string)
		return strings.TrimSpace(command)
	}
	if call.Name == "ssh_exec" {
		host, _ := call.Input["host"].(string)
		command, _ := call.Input["command"].(string)
		return strings.TrimSpace("ssh " + host + " · " + command)
	}
	return ""
}

func (m *Model) beginExecution(call agentic.ToolUse) {
	m.execution = &executionSession{
		callID: call.ID, name: call.Name, command: commandDescription(call),
		status: ToolActivityRunning, startedAt: time.Now(),
	}
	if item := m.findToolActivity(call.ID); item != nil {
		item.Status = ToolActivityRunning
		item.StartedAt = m.execution.startedAt
		item.FinishedAt = time.Time{}
	}
	m.executionViewport.SetContent(m.theme.muted.Render("Waiting for command output…"))
	m.updateExecutionViewport()
	m.resizeConversation()
}

func (m *Model) appendExecutionOutput(callID, output string) {
	if m.execution == nil || callID == "" || m.execution.callID != callID || output == "" {
		return
	}
	output = strings.ToValidUTF8(output, "�")
	remaining := maxExecutionViewerBytes - m.execution.output.Len()
	if remaining <= 0 {
		m.markExecutionOutputTruncated()
		return
	}
	if len(output) > remaining {
		output = output[:remaining]
		for len(output) > 0 && !utf8.ValidString(output) {
			output = output[:len(output)-1]
		}
		m.execution.truncated = true
	}
	_, _ = m.execution.output.WriteString(output)
	if m.execution.truncated {
		m.markExecutionOutputTruncated()
	}
	m.refreshExecutionViewport(false)
}

// reconcileExecutionOutput replaces the streamed prefix with the process
// runner's final bounded capture. This recovers output if intermediate UI
// events were delayed or lost and avoids duplicating chunks already displayed.
func (m *Model) reconcileExecutionOutput(callID, output string) {
	if m.execution == nil || callID == "" || m.execution.callID != callID || output == "" {
		return
	}
	output = strings.ToValidUTF8(output, "�")
	if len(output) > maxExecutionViewerBytes {
		output = output[:maxExecutionViewerBytes]
		for len(output) > 0 && !utf8.ValidString(output) {
			output = output[:len(output)-1]
		}
		m.execution.truncated = true
	}
	m.execution.output.Reset()
	m.execution.truncated = false
	_, _ = m.execution.output.WriteString(output)
	if m.execution.truncated {
		m.markExecutionOutputTruncated()
	}
	m.refreshExecutionViewport(false)
}

func (m *Model) markExecutionOutputTruncated() {
	if m.execution == nil || strings.HasSuffix(m.execution.output.String(), "\n[viewer output truncated]\n") {
		return
	}
	m.execution.truncated = true
	_, _ = m.execution.output.WriteString("\n[viewer output truncated]\n")
}

func (m *Model) finishExecution(callID string, status ToolActivityStatus, errText string) {
	if m.execution == nil || callID == "" || m.execution.callID != callID {
		return
	}
	m.execution.status = status
	m.execution.err = errText
	m.execution.finished = time.Now()
	if item := m.findToolActivity(callID); item != nil {
		item.Status = status
		item.Error = errText
		item.FinishedAt = m.execution.finished
		m.refreshActivityViewport(false)
	}
	m.refreshExecutionViewport(false)
	m.resizeConversation()
}

func (m *Model) dismissExecution() {
	if m.execution == nil || m.execution.status == ToolActivityRunning || m.execution.status == ToolActivityQueued {
		return
	}
	m.execution = nil
	m.executionViewport.SetContent("")
	m.advanceApprovalQueue()
	m.resizeConversation()
}

func (m *Model) refreshExecutionViewport(followOutput bool) {
	if m.execution == nil {
		return
	}
	wasAtBottom := m.executionViewport.AtBottom()
	content := activityevents.FormatOutput(m.execution.output.String())
	if content == "" {
		switch m.execution.status {
		case ToolActivityCompleted:
			content = m.theme.muted.Render("Command completed with no output.")
		case ToolActivityFailed:
			content = m.theme.muted.Render("No output captured.")
		case ToolActivityFinished:
			content = m.theme.muted.Render("Command finished, but the live output/completion event was not received.")
		default:
			content = m.theme.muted.Render("Waiting for command output…")
		}
	}
	m.executionViewport.SetContent(content)
	m.updateExecutionViewport()
	if followOutput || wasAtBottom {
		m.executionViewport.GotoBottom()
	}
}

func (m *Model) updateExecutionViewport() {
	if m.width <= 0 {
		m.executionViewport.SetWidth(1)
		m.executionViewport.SetHeight(1)
		return
	}
	height := min(8, max(2, m.height/4))
	if m.height > 0 {
		height = min(height, max(1, m.height-18))
	}
	m.executionViewport.SetWidth(max(1, m.width-8))
	m.executionViewport.SetHeight(height)
	m.executionViewport.SoftWrap = true
	m.executionViewport.MouseWheelEnabled = true
}

func (m *Model) executionView() string {
	if m.execution == nil {
		return ""
	}

	var b strings.Builder
	label := "Command running"
	style := m.theme.activityRun
	switch m.execution.status {
	case ToolActivityCompleted:
		label, style = "Command completed", m.theme.activityOK
	case ToolActivityFailed:
		label, style = "Command failed", m.theme.error
	case ToolActivityRejected:
		label, style = "Command rejected", m.theme.muted
	case ToolActivityFinished:
		label, style = "Command finished · status unconfirmed", m.theme.warning
	}
	b.WriteString(style.Render(label) + "  " + m.theme.muted.Render(operationLabel(m.execution.name)) + "\n")
	if m.execution.command != "" {
		command := strings.TrimSpace(m.execution.command)
		const maxCommandRunes = 180
		runes := []rune(command)
		if len(runes) > maxCommandRunes {
			command = string(runes[:maxCommandRunes]) + "…"
		}
		b.WriteString(m.theme.muted.Render("$ "+command) + "\n")
	}
	b.WriteString(m.executionViewport.View() + "\n")

	if m.execution.err != "" {
		b.WriteString(m.theme.error.Render("Error: "+m.execution.err) + "\n")
	}
	if m.execution.status == ToolActivityRunning || m.execution.status == ToolActivityQueued {
		b.WriteString(m.theme.muted.Render("Ctrl+C cancel · PgUp/PgDn scroll output"))
	} else {
		duration := m.executionDuration()
		b.WriteString(m.theme.muted.Render(fmt.Sprintf("Finished in %s · Enter/Esc dismiss", duration)))
	}
	return m.theme.approval.Width(max(1, m.width-4)).Render(b.String())
}

func (m *Model) executionDuration() time.Duration {
	if m.execution == nil {
		return 0
	}
	end := m.execution.finished
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(m.execution.startedAt).Round(time.Millisecond)
}

func (m *Model) approvalPaneView() string {
	if m.execution != nil {
		return m.executionView()
	}
	return m.approvalView()
}
