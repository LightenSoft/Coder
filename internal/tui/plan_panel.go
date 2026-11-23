package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ubpat16/coder/internal/session"
)

const planSplitBreakpoint = 108

func waitPlanEvent(events <-chan session.PlanEvent) tea.Cmd {
	if events == nil {
		return nil
	}
	return func() tea.Msg {
		event, ok := <-events
		return planEventMsg{event: event, ok: ok}
	}
}

func planClockTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return planClockTickMsg{} })
}

func (m *Model) ensurePlanClock() tea.Cmd {
	if m.plan == nil || !m.planOpen || !m.busy || m.planClockRunning {
		return nil
	}
	m.planClockRunning = true
	return planClockTick()
}

func (m *Model) reloadPlanFromStore() {
	if m.sessions == nil || m.sessionID == "" {
		m.plan = nil
		m.planOpen = false
		m.planFocus = false
		m.refreshPlanViewport()
		return
	}
	previousPlanID := ""
	if m.plan != nil {
		previousPlanID = m.plan.ID
	}
	plan, err := m.sessions.LoadPlan(m.sessionID)
	if err != nil {
		if !errors.Is(err, session.ErrPlanNotFound) {
			m.addLog(m.theme.warning.Render("Could not load implementation plan: ") + err.Error())
		}
		m.plan = nil
		m.planOpen = false
		m.planFocus = false
		m.planCursor = 0
		m.planCursorTouched = false
		m.refreshPlanViewport()
		return
	}
	m.plan = plan
	if previousPlanID != plan.ID {
		m.planCursorTouched = false
		m.planSelectedTaskID = ""
		if plan.Status == session.PlanActive || plan.Status == session.PlanPaused {
			m.planOpen = true
		}
	}
	if m.planCursorTouched && m.planSelectedTaskID != "" {
		found := false
		for index, task := range plan.Tasks {
			if task.ID == m.planSelectedTaskID {
				m.planCursor = index
				found = true
				break
			}
		}
		if !found {
			m.planCursorTouched = false
		}
	}
	if !m.planCursorTouched {
		m.planCursor = preferredPlanTask(plan)
	}
	if m.planCursor >= len(plan.Tasks) {
		m.planCursor = max(0, len(plan.Tasks)-1)
	}
	if m.planCursor < 0 {
		m.planCursor = 0
	}
	m.planSelectedTaskID = ""
	if len(plan.Tasks) > 0 {
		m.planSelectedTaskID = plan.Tasks[m.planCursor].ID
	}
	m.refreshPlanViewport()
}

func (m *Model) planNarrowMode() bool {
	return m.width > 0 && m.width < planSplitBreakpoint
}

func (m *Model) planVisibleInSplit() bool {
	return m.plan != nil && m.planOpen && !m.planNarrowMode()
}

func (m *Model) planPanelWidth() int {
	return min(46, max(34, m.width/3))
}

func (m *Model) planSummaryView() string {
	if m.plan == nil {
		return ""
	}
	completed, total, _ := planTaskCounts(m.plan)
	status := ""
	if m.plan.Status != session.PlanActive {
		status = " [" + string(m.plan.Status) + "]"
	}
	text := fmt.Sprintf("Plan %s%s · %d/%d done · Ctrl+P view", truncatePlanText(m.plan.Title, max(4, m.width-34)), status, completed, total)
	return lipgloss.NewStyle().Width(max(1, m.width)).Foreground(lipgloss.Color("245")).Render(text)
}

func (m *Model) refreshPlanViewport() {
	if m.plan == nil {
		m.planViewport.SetContent(m.theme.muted.Render("No implementation plan for this session."))
		return
	}
	width := max(18, m.planViewport.Width())
	var lines []string
	lines = append(lines,
		m.theme.assistant.Render("IMPLEMENTATION PLAN"),
		m.theme.muted.Render(string(m.plan.Status)+"  ·  revision "+fmt.Sprint(m.plan.Revision)),
		lipgloss.NewStyle().Width(width).Render(m.plan.Title),
		lipgloss.NewStyle().Width(width).Foreground(lipgloss.Color("245")).Render(m.plan.Objective),
	)
	completed, total, blocked := planTaskCounts(m.plan)
	percent := 0
	if total > 0 {
		percent = completed * 100 / total
	}
	barWidth := max(6, min(16, width-22))
	filled := 0
	if total > 0 {
		filled = completed * barWidth / total
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", max(0, barWidth-filled))
	lines = append(lines, fmt.Sprintf("%s %d%%  %d/%d done  ·  %d blocked", bar, percent, completed, total, blocked), "")
	lines = append(lines, m.theme.assistant.Render("LIVE EXECUTION"), m.planLiveStatusLine())
	if task := activePlanTask(m.plan); task != nil {
		lines = append(lines, lipgloss.NewStyle().Width(width).Render("Task: "+task.ID+" · "+task.Title))
	}
	if m.busy || m.pending != nil {
		if activity := m.currentToolActivity(); activity != nil {
			lines = append(lines, lipgloss.NewStyle().Width(width).Render("Tool: "+operationLabel(activity.Name)+" · "+m.toolActivityDuration(*activity)))
		}
	}
	lines = append(lines, "")

	taskRows := max(1, m.planViewport.Height()-12)
	start := max(0, m.planCursor-taskRows/2)
	end := min(len(m.plan.Tasks), start+taskRows)
	if end == len(m.plan.Tasks) {
		start = max(0, end-taskRows)
	}
	if start > 0 {
		lines = append(lines, m.theme.muted.Render(fmt.Sprintf("… %d earlier tasks", start)))
	}
	for index := start; index < end; index++ {
		task := m.plan.Tasks[index]
		icon, style := planTaskMarker(task.Status, m.theme)
		marker := "  "
		if index == m.planCursor {
			marker = "› "
		}
		titleWidth := max(8, width-17)
		line := fmt.Sprintf("%s%s %-10s %s", marker, style.Render(icon), task.ID, truncatePlanText(task.Title, titleWidth))
		if index == m.planCursor {
			line = m.theme.activityRun.Bold(true).Render(line)
		}
		lines = append(lines, line)
	}
	if end < len(m.plan.Tasks) {
		lines = append(lines, m.theme.muted.Render(fmt.Sprintf("… %d more tasks", len(m.plan.Tasks)-end)))
	}

	if m.planDetails && len(m.plan.Tasks) > 0 {
		task := m.plan.Tasks[m.planCursor]
		lines = append(lines, "", m.theme.assistant.Render(task.ID+" · "+task.Title))
		if task.Description != "" {
			lines = append(lines, lipgloss.NewStyle().Width(width).Render(task.Description))
		}
		if len(task.DependsOn) > 0 {
			lines = append(lines, m.theme.muted.Render("Depends on: "+strings.Join(task.DependsOn, ", ")))
		}
		if len(task.AcceptanceCriteria) > 0 {
			lines = append(lines, m.theme.muted.Render("Acceptance criteria:"))
			for _, criterion := range task.AcceptanceCriteria {
				lines = append(lines, lipgloss.NewStyle().Width(width).Render("  • "+criterion))
			}
		}
		if task.Notes != "" {
			lines = append(lines, m.theme.muted.Render("Progress notes:"), lipgloss.NewStyle().Width(width).Render(task.Notes))
		}
		if task.Verification != "" {
			lines = append(lines, m.theme.activityOK.Render("Verification:"), lipgloss.NewStyle().Width(width).Render(task.Verification))
		}
		if len(task.AffectedFiles) > 0 {
			lines = append(lines, m.theme.muted.Render("Files: "+strings.Join(task.AffectedFiles, ", ")))
		}
	}

	if len(m.plan.Decisions) > 0 && !m.planDetails {
		lines = append(lines, "", m.theme.assistant.Render("RECENT DECISIONS"))
		start := max(0, len(m.plan.Decisions)-2)
		for _, decision := range m.plan.Decisions[start:] {
			lines = append(lines, lipgloss.NewStyle().Width(width).Render("• "+decision.Decision))
		}
	}
	lines = append(lines, "", m.theme.muted.Render("↑/↓ select  ·  Enter details  ·  Tab return"))
	m.planViewport.SetContent(strings.Join(lines, "\n"))
}

func (m *Model) planLiveStatusLine() string {
	switch {
	case m.recovering:
		return m.theme.warning.Render("◷ Recovering durable checkpoint…")
	case m.pending != nil:
		return m.theme.warning.Render("◷ Waiting for tool approval")
	case m.busy:
		elapsed := ""
		if !m.started.IsZero() {
			elapsed = " · " + time.Since(m.started).Round(time.Second).String()
		}
		return m.theme.activityRun.Render("● Agent running" + elapsed)
	case m.plan.Status == session.PlanPaused:
		return m.theme.warning.Render("Ⅱ Plan paused")
	case m.plan.Status == session.PlanCompleted:
		return m.theme.activityOK.Render("✓ Plan completed")
	case m.plan.Status == session.PlanCancelled:
		return m.theme.muted.Render("⊘ Plan cancelled")
	default:
		return m.theme.muted.Render("○ Agent idle")
	}
}

func (m *Model) currentToolActivity() *ToolActivity {
	for index := len(m.activities) - 1; index >= 0; index-- {
		item := &m.activities[index]
		if item.Status == ToolActivityRunning || item.Status == ToolActivityAwaitingApproval || item.Status == ToolActivityQueued {
			return item
		}
	}
	return nil
}

func (m *Model) handlePlanKey(key string) bool {
	if m.plan == nil {
		return false
	}
	if key == "ctrl+p" {
		if m.planNarrowMode() {
			m.planOpen = true
			m.planFocus = !m.planFocus
		} else {
			m.planOpen = !m.planOpen
			m.planFocus = false
		}
		m.resizeConversation()
		return true
	}
	if !m.planOpen {
		return false
	}
	if !m.planFocus && !m.planNarrowMode() && key == "tab" && m.pending == nil {
		m.planFocus = true
		m.refreshPlanViewport()
		m.resizeConversation()
		return true
	}
	if !m.planFocus {
		return false
	}
	switch key {
	case "esc", "tab":
		m.planFocus = false
		m.resizeConversation()
		return true
	case "up", "ctrl+k":
		m.movePlanCursor(-1)
		return true
	case "down", "ctrl+j":
		m.movePlanCursor(1)
		return true
	case "enter":
		m.planDetails = !m.planDetails
		m.refreshPlanViewport()
		return true
	case "pgup":
		m.planViewport.PageUp()
		return true
	case "pgdown":
		m.planViewport.PageDown()
		return true
	case "ctrl+home":
		m.planViewport.GotoTop()
		return true
	case "ctrl+end":
		m.planViewport.GotoBottom()
		return true
	}
	return false
}

func (m *Model) movePlanCursor(delta int) {
	if m.plan == nil || len(m.plan.Tasks) == 0 {
		return
	}
	m.planCursor = min(len(m.plan.Tasks)-1, max(0, m.planCursor+delta))
	m.planCursorTouched = true
	m.planSelectedTaskID = m.plan.Tasks[m.planCursor].ID
	m.refreshPlanViewport()
	m.planViewport.GotoTop()
}

func planTaskCounts(plan *session.Plan) (completed, total, blocked int) {
	if plan == nil {
		return 0, 0, 0
	}
	total = len(plan.Tasks)
	for _, task := range plan.Tasks {
		switch task.Status {
		case session.TaskCompleted:
			completed++
		case session.TaskBlocked:
			blocked++
		}
	}
	return completed, total, blocked
}

func preferredPlanTask(plan *session.Plan) int {
	if plan == nil || len(plan.Tasks) == 0 {
		return 0
	}
	for index, task := range plan.Tasks {
		if task.Status == session.TaskInProgress {
			return index
		}
	}
	for index, task := range plan.Tasks {
		if task.Status == session.TaskPending {
			return index
		}
	}
	return len(plan.Tasks) - 1
}

func activePlanTask(plan *session.Plan) *session.PlanTask {
	if plan == nil {
		return nil
	}
	for index := range plan.Tasks {
		if plan.Tasks[index].Status == session.TaskInProgress {
			return &plan.Tasks[index]
		}
	}
	return nil
}

func planTaskMarker(status session.TaskStatus, uiTheme theme) (string, lipgloss.Style) {
	switch status {
	case session.TaskCompleted:
		return "✓", uiTheme.activityOK
	case session.TaskInProgress:
		return "●", uiTheme.activityRun
	case session.TaskBlocked:
		return "!", uiTheme.warning
	default:
		return "○", uiTheme.muted
	}
}

func truncatePlanText(value string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(value))
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return string(runes)
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}
