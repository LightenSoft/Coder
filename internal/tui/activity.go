package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	agentic "github.com/regularkevvv/agentic"

	activityevents "github.com/ubpat16/coder/internal/activity"
)

type ToolActivityStatus string

const (
	ToolActivityQueued           ToolActivityStatus = "queued"
	ToolActivityAwaitingApproval ToolActivityStatus = "awaiting approval"
	ToolActivityRunning          ToolActivityStatus = "running"
	ToolActivityCompleted        ToolActivityStatus = "completed"
	ToolActivityFailed           ToolActivityStatus = "failed"
	ToolActivityRejected         ToolActivityStatus = "rejected"
	ToolActivitySuspended        ToolActivityStatus = "suspended"
)

const maxActivityViewportHeight = 8

type ToolActivity struct {
	ID         string
	CallID     string
	Name       string
	Arguments  string
	Result     string
	Error      string
	Status     ToolActivityStatus
	Attempt    int
	StartedAt  time.Time
	FinishedAt time.Time
}

type activityEventMsg struct {
	event activityevents.Event
}

var (
	activityMutedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	activitySuccessStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	activityRunningStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("81"))
	activityErrorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	activityHeaderStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("252"))
	activitySelected     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
)

func waitActivity(broker *activityevents.Broker) tea.Cmd {
	if broker == nil || broker.Events() == nil {
		return nil
	}
	return func() tea.Msg {
		event, ok := <-broker.Events()
		if !ok {
			return activityEventMsg{}
		}
		return activityEventMsg{event: event}
	}
}

func (m *Model) handleActivityEvent(event activityevents.Event) {
	if event.Type == "" {
		return
	}
	item := m.findToolActivity(event.CallID)
	if item == nil && event.CallID == "" {
		item = m.findPendingToolActivity(event.Name)
	}
	if item == nil {
		item = m.newToolActivity(event.CallID, event.Name)
	}
	if event.Name != "" {
		item.Name = event.Name
	}
	if event.Arguments != "" {
		item.Arguments = event.Arguments
	}
	if event.Attempt > 0 {
		item.Attempt = event.Attempt
	}

	switch event.Type {
	case activityevents.EventStarted:
		item.Status = ToolActivityRunning
		item.StartedAt = event.At
		if item.StartedAt.IsZero() {
			item.StartedAt = time.Now()
		}
		item.FinishedAt = time.Time{}
		item.Result, item.Error = "", ""
	case activityevents.EventCompleted:
		item.Status = ToolActivityCompleted
		item.Result = event.Result
		item.FinishedAt = event.At
		if item.FinishedAt.IsZero() {
			item.FinishedAt = time.Now()
		}
	case activityevents.EventSuspended:
		item.Status = ToolActivitySuspended
		item.Result = event.Result
		item.FinishedAt = event.At
		if item.FinishedAt.IsZero() {
			item.FinishedAt = time.Now()
		}
	case activityevents.EventFailed:
		item.Status = ToolActivityFailed
		item.Error = event.Error
		item.FinishedAt = event.At
		if item.FinishedAt.IsZero() {
			item.FinishedAt = time.Now()
		}
		m.activityOpen = true
		m.activityExpanded[item.ID] = true
	}
	m.activityCursor = m.activityIndex(item.ID)
	m.refreshActivityViewport(event.Type == activityevents.EventFailed)
	m.resizeConversation()
}

func (m *Model) addToolPreview(call *agentic.ToolUse) {
	if call == nil {
		return
	}
	item := m.findToolActivity(call.ID)
	if item == nil && call.ID == "" {
		item = m.findPendingToolActivity(call.Name)
	}
	if item == nil {
		item = m.newToolActivity(call.ID, call.Name)
	}
	item.Name = call.Name
	item.Arguments = activityevents.FormatPayload(call.Input)
	if item.Status == "" {
		item.Status = ToolActivityQueued
	}
	m.activityCursor = m.activityIndex(item.ID)
	m.refreshActivityViewport(false)
	m.resizeConversation()
}

func (m *Model) markToolAwaitingApproval(call agentic.ToolUse) {
	m.addToolPreview(&call)
	item := m.findToolActivity(call.ID)
	if item == nil && call.ID == "" {
		item = m.findPendingToolActivity(call.Name)
	}
	if item != nil {
		item.Status = ToolActivityAwaitingApproval
	}
	m.refreshActivityViewport(false)
	m.resizeConversation()
}

func (m *Model) markToolRejected(call agentic.ToolUse) {
	m.addToolPreview(&call)
	item := m.findToolActivity(call.ID)
	if item == nil && call.ID == "" {
		item = m.findPendingToolActivity(call.Name)
	}
	if item != nil {
		item.Status = ToolActivityRejected
		item.FinishedAt = time.Now()
	}
	m.refreshActivityViewport(false)
	m.resizeConversation()
}

func (m *Model) newToolActivity(callID, name string) *ToolActivity {
	id := callID
	if id == "" {
		id = fmt.Sprintf("%s-%d", name, len(m.activities)+1)
	}
	item := ToolActivity{ID: id, CallID: callID, Name: name, Status: ToolActivityQueued}
	m.activities = append(m.activities, item)
	return &m.activities[len(m.activities)-1]
}

func (m *Model) findToolActivity(callID string) *ToolActivity {
	if callID == "" {
		return nil
	}
	for i := range m.activities {
		if m.activities[i].CallID == callID || m.activities[i].ID == callID {
			return &m.activities[i]
		}
	}
	return nil
}

func (m *Model) findPendingToolActivity(name string) *ToolActivity {
	for i := len(m.activities) - 1; i >= 0; i-- {
		item := &m.activities[i]
		if item.Name == name && (item.Status == ToolActivityQueued || item.Status == ToolActivityAwaitingApproval || item.Status == ToolActivityRunning) {
			return item
		}
	}
	return nil
}

func (m *Model) activityIndex(id string) int {
	for i := range m.activities {
		if m.activities[i].ID == id {
			return i
		}
	}
	return -1
}

func (m *Model) resetActivity() {
	m.activities = nil
	m.activityExpanded = make(map[string]bool)
	m.activityCursor = -1
	m.activityOpen = false
	m.refreshActivityViewport(true)
}

func (m *Model) handleActivityKey(key string) bool {
	switch key {
	case "ctrl+t":
		m.activityOpen = !m.activityOpen
		m.refreshActivityViewport(true)
		m.resizeConversation()
		return true
	case "ctrl+o":
		if len(m.activities) == 0 {
			return true
		}
		if m.activityCursor < 0 || m.activityCursor >= len(m.activities) {
			m.activityCursor = len(m.activities) - 1
		}
		selected := m.activities[m.activityCursor]
		m.activityExpanded[selected.ID] = !m.activityExpanded[selected.ID]
		m.activityOpen = true
		m.refreshActivityViewport(false)
		m.resizeConversation()
		return true
	case "ctrl+k":
		if len(m.activities) == 0 {
			return true
		}
		if m.activityCursor > 0 {
			m.activityCursor--
		}
		m.activityOpen = true
		m.refreshActivityViewport(false)
		m.resizeConversation()
		return true
	case "ctrl+j":
		if len(m.activities) == 0 {
			return true
		}
		if m.activityCursor < len(m.activities)-1 {
			m.activityCursor++
		}
		m.activityOpen = true
		m.refreshActivityViewport(false)
		m.resizeConversation()
		return true
	case "alt+pgup":
		if m.activityOpen {
			m.activityViewport.PageUp()
			return true
		}
	case "alt+pgdown":
		if m.activityOpen {
			m.activityViewport.PageDown()
			return true
		}
	}
	return false
}

func (m *Model) activityHeaderView() string {
	completed, queued, running, failed, waiting, suspended, rejected := 0, 0, 0, 0, 0, 0, 0
	for _, item := range m.activities {
		switch item.Status {
		case ToolActivityCompleted:
			completed++
		case ToolActivityQueued:
			queued++
		case ToolActivityRunning:
			running++
		case ToolActivityAwaitingApproval:
			waiting++
		case ToolActivityFailed:
			failed++
		case ToolActivitySuspended:
			suspended++
		case ToolActivityRejected:
			rejected++
		}
	}
	parts := make([]string, 0, 4)
	if completed > 0 {
		parts = append(parts, fmt.Sprintf("%d completed", completed))
	}
	if queued > 0 {
		parts = append(parts, fmt.Sprintf("%d queued", queued))
	}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", running))
	}
	if waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d awaiting approval", waiting))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if suspended > 0 {
		parts = append(parts, fmt.Sprintf("%d suspended", suspended))
	}
	if rejected > 0 {
		parts = append(parts, fmt.Sprintf("%d rejected", rejected))
	}

	action := "Ctrl+T to expand"
	if m.activityOpen {
		action = "Ctrl+T collapse · Ctrl+O details · Ctrl+J/K select"
	}
	label := activityHeaderStyle.Render("Activity")
	if len(parts) > 0 {
		label += mutedStyle.Render("  ·  " + strings.Join(parts, "  ·  "))
	}
	firstLine := label + "  " + activityMutedStyle.Render(action)
	scope := "Last execution"
	if m.busy {
		scope = "Current execution"
	}
	secondLine := activityMutedStyle.Render(fmt.Sprintf("%s · %d tool calls", scope, len(m.activities)))
	if len(m.activities) == 0 {
		secondLine = activityMutedStyle.Render("No tool calls yet")
	}
	return strings.Join([]string{
		lipgloss.NewStyle().Width(max(1, m.width)).Render(firstLine),
		lipgloss.NewStyle().Width(max(1, m.width)).Render(secondLine),
	}, "\n")
}

func (m *Model) activityView() string {
	header := m.activityHeaderView()
	if !m.activityOpen {
		return header
	}
	return header + "\n" + m.activityViewport.View()
}

func (m *Model) refreshActivityViewport(followOutput bool) {
	if m.activityViewport.Width() <= 0 {
		m.activityViewport.SetWidth(max(1, m.width))
	}
	content := m.activityContent()
	if content == "" {
		content = activityMutedStyle.Render("No tool activity yet. Tool executions will appear here.")
	}
	wasAtBottom := m.activityViewport.AtBottom()
	m.activityViewport.SetContent(content)
	m.updateActivityViewportHeight()
	if followOutput || wasAtBottom {
		m.activityViewport.GotoBottom()
	}
}

// updateActivityViewportHeight keeps the expanded Activity panel bounded while
// preserving enough room for the conversation, composer, and footer on small
// terminals. The panel's header is accounted for by activityView itself.
func (m *Model) updateActivityViewportHeight() {
	if m.width <= 0 {
		m.activityViewport.SetHeight(1)
		return
	}
	height := maxActivityViewportHeight
	if m.height > 0 {
		reserved := lipgloss.Height(m.headerView()) + lipgloss.Height(m.composerView()) + lipgloss.Height(m.statusView())
		if approval := m.approvalView(); approval != "" {
			reserved += lipgloss.Height(approval)
		}
		// Leave at least three rows for conversation content and reserve the
		// actual Activity header height, which adapts with the UI design.
		activityHeaderHeight := lipgloss.Height(m.activityHeaderView())
		height = min(height, max(1, m.height-reserved-activityHeaderHeight-3))
	}
	if lines := m.activityViewport.TotalLineCount(); lines > 0 {
		height = min(height, lines)
	}
	m.activityViewport.SetWidth(max(1, m.width))
	m.activityViewport.SetHeight(max(1, height))
}

func (m *Model) activityContent() string {
	if len(m.activities) == 0 {
		return ""
	}
	var lines []string
	for i, item := range m.activities {
		icon := "○"
		style := activityMutedStyle
		switch item.Status {
		case ToolActivityRunning:
			icon, style = "●", activityRunningStyle
		case ToolActivityAwaitingApproval:
			icon, style = "◷", warningStyle
		case ToolActivityCompleted:
			icon, style = "✓", activitySuccessStyle
		case ToolActivityFailed:
			icon, style = "✗", activityErrorStyle
		case ToolActivityRejected:
			icon, style = "⊘", activityMutedStyle
		case ToolActivitySuspended:
			icon, style = "◷", warningStyle
		case ToolActivityQueued:
			icon, style = "◌", activityMutedStyle
		}
		name := item.Name
		if name == "" {
			name = "tool"
		}
		detailMarker := "▸"
		if m.activityExpanded[item.ID] {
			detailMarker = "▾"
		}
		line := fmt.Sprintf("%s  %s  %-24s  %s", activityMutedStyle.Render(detailMarker), style.Render(icon), name, activityMutedStyle.Render(m.toolActivityDuration(item)))
		if i == m.activityCursor {
			line = activitySelected.Render("› ") + line
		} else {
			line = "  " + line
		}
		lines = append(lines, line)
		if m.activityExpanded[item.ID] {
			if item.Attempt > 1 {
				lines = append(lines, activityMutedStyle.Render(fmt.Sprintf("     Attempt: %d", item.Attempt)))
			}
			if item.Arguments != "" {
				lines = append(lines, activityMutedStyle.Render("     Arguments:"))
				lines = append(lines, indentActivity(item.Arguments, "       ")...)
			}
			if item.Result != "" {
				lines = append(lines, activityMutedStyle.Render("     Result:"))
				lines = append(lines, indentActivity(item.Result, "       ")...)
			}
			if item.Error != "" {
				lines = append(lines, activityErrorStyle.Render("     Error: "+item.Error))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) toolActivityDuration(item ToolActivity) string {
	if item.StartedAt.IsZero() {
		return string(item.Status)
	}
	end := item.FinishedAt
	if end.IsZero() {
		end = time.Now()
	}
	return end.Sub(item.StartedAt).Round(time.Millisecond).String()
}

func indentActivity(value, prefix string) []string {
	var lines []string
	for _, line := range strings.Split(value, "\n") {
		lines = append(lines, prefix+line)
	}
	return lines
}
