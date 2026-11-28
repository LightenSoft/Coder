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
	if !m.hasPlanPanel() || !m.planOpen || !m.busy || m.planClockRunning {
		return nil
	}
	m.planClockRunning = true
	return planClockTick()
}

func (m *Model) reloadPlanFromStore() {
	if m.sessions == nil || m.sessionID == "" {
		m.plan = nil
		m.workflow = nil
		m.planOpen = false
		m.planFocus = false
		m.refreshPlanViewport()
		return
	}
	previousPlanID := ""
	if m.plan != nil {
		previousPlanID = m.plan.ID
	}

	workflow, workflowErr := m.sessions.LoadPlanningWorkflow(m.sessionID)
	if workflowErr != nil && !errors.Is(workflowErr, session.ErrPlanningNotFound) {
		m.addLog(m.theme.warning.Render("Could not load planning workflow: ") + workflowErr.Error())
		m.workflow = nil
	} else {
		m.workflow = workflow
	}

	plan, planErr := m.sessions.LoadPlan(m.sessionID)
	if planErr != nil && !errors.Is(planErr, session.ErrPlanNotFound) {
		m.addLog(m.theme.warning.Render("Could not load implementation plan: ") + planErr.Error())
	}
	if errors.Is(planErr, session.ErrPlanNotFound) {
		plan = nil
	}
	m.plan = plan
	if !m.hasPlanPanel() {
		m.planOpen = false
		m.planFocus = false
		m.planCursor = 0
		m.planCursorTouched = false
		m.planSelectedTaskID = ""
		m.refreshPlanViewport()
		return
	}

	if previousPlanID != "" && (plan == nil || previousPlanID != plan.ID) {
		m.planCursorTouched = false
		m.planSelectedTaskID = ""
	}
	if workflow != nil {
		m.planOpen = workflow.Stage != session.PlanningCompleted && workflow.Stage != session.PlanningCancelled || m.planOpen
	}
	if plan != nil && (plan.Status == session.PlanActive || plan.Status == session.PlanPaused || plan.Status == session.PlanAwaitingApproval) {
		m.planOpen = true
	}
	if plan == nil || len(plan.Tasks) == 0 {
		m.planCursor = 0
		m.planSelectedTaskID = ""
		m.refreshPlanViewport()
		return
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
	m.planCursor = max(0, min(m.planCursor, len(plan.Tasks)-1))
	m.planSelectedTaskID = plan.Tasks[m.planCursor].ID
	m.refreshPlanViewport()
}

func (m *Model) hasPlanPanel() bool {
	return m.plan != nil || m.workflow != nil
}

func (m *Model) planNarrowMode() bool {
	return m.width > 0 && m.width < planSplitBreakpoint
}

func (m *Model) planVisibleInSplit() bool {
	return m.hasPlanPanel() && m.planOpen && !m.planNarrowMode()
}

// planViewportContains reports whether a terminal mouse coordinate falls
// inside the currently rendered plan viewport. Coordinates are zero-based,
// matching Bubble Tea's Mouse messages.
func (m *Model) planViewportContains(x, y int) bool {
	if !m.hasPlanPanel() || !m.planOpen || m.costView || m.width <= 0 || m.planViewport.Height() <= 0 {
		return false
	}
	top := lipgloss.Height(m.headerView())
	if y < top || y >= top+m.planViewport.Height() {
		return false
	}
	if m.planVisibleInSplit() {
		left := m.width - m.planPanelWidth()
		return x >= left && x < m.width
	}
	return m.planNarrowMode() && m.planFocus && x >= 0 && x < m.width
}

func (m *Model) planPanelWidth() int {
	return min(46, max(34, m.width/3))
}

func (m *Model) planSummaryView() string {
	if !m.hasPlanPanel() {
		return ""
	}
	if m.plan == nil {
		objective := "Planning"
		stage := ""
		if m.workflow != nil {
			objective = m.workflow.Objective
			stage = " [" + string(m.workflow.Stage) + "]"
		}
		text := fmt.Sprintf("%s%s · Ctrl+P view", truncatePlanText(objective, max(4, m.width-28)), stage)
		return lipgloss.NewStyle().Width(max(1, m.width)).Foreground(lipgloss.Color("245")).Render(text)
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
	if !m.hasPlanPanel() {
		m.planTaskLineOffsets = nil
		m.planViewport.SetContent(m.theme.muted.Render("No planning workflow or implementation plan for this session."))
		return
	}
	width := max(18, m.planViewport.Width())
	var lines []string
	if m.workflow != nil {
		lines = append(lines,
			m.theme.assistant.Render("DESIGN & PLANNING"),
			m.theme.muted.Render(string(m.workflow.Stage)+"  ·  revision "+fmt.Sprint(m.workflow.Revision)),
			lipgloss.NewStyle().Width(width).Render(m.workflow.Objective),
		)
		if pending := m.pendingPlanningRecommendation(); pending != nil {
			lines = append(lines, "", m.theme.warning.Render("AWAITING YOUR DECISION"), m.theme.assistant.Render(pending.Topic+" · "+pending.Title), lipgloss.NewStyle().Width(width).Render(pending.Proposal))
		}
		if len(m.workflow.Recommendations) > 0 {
			lines = append(lines, "", m.theme.assistant.Render("RECOMMENDATIONS"))
			for _, recommendation := range m.workflow.Recommendations {
				marker, style := "○", m.theme.muted
				switch recommendation.Status {
				case session.RecommendationAccepted:
					marker, style = "✓", m.theme.activityOK
				case session.RecommendationPending:
					marker, style = "●", m.theme.activityRun
				case session.RecommendationRejected:
					marker, style = "×", m.theme.error
				case session.RecommendationChangesRequested:
					marker, style = "↻", m.theme.warning
				case session.RecommendationSuperseded:
					marker, style = "↪", m.theme.muted
				}
				lines = append(lines, lipgloss.NewStyle().Width(width).Render(style.Render(marker)+" "+recommendation.Topic+" · "+recommendation.Title+" ["+string(recommendation.Status)+"]"))
				if recommendation.Status == session.RecommendationPending {
					lines = append(lines, lipgloss.NewStyle().Width(width).Render("  "+recommendation.Proposal))
				}
				if recommendation.Feedback != "" {
					lines = append(lines, lipgloss.NewStyle().Width(width).Foreground(lipgloss.Color("245")).Render("  Feedback: "+recommendation.Feedback))
				}
			}
		}
		if m.workflow.PlanFeedback != "" {
			lines = append(lines, "", m.theme.warning.Render("FINAL-PLAN FEEDBACK"), lipgloss.NewStyle().Width(width).Render(m.workflow.PlanFeedback))
		}
		lines = append(lines, "")
	}

	if m.plan == nil {
		m.planTaskLineOffsets = nil
		lines = append(lines, m.theme.muted.Render("The final implementation plan has not been drafted yet."))
		lines = append(lines, "", m.planLiveStatusLine(), m.theme.muted.Render("Ctrl+P hide  ·  /plan show"))
		m.planViewport.SetContent(strings.Join(lines, "\n"))
		return
	}

	lines = append(lines,
		m.theme.assistant.Render("FINAL IMPLEMENTATION PLAN"),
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

	// Keep every task in the viewport content. Previously only a slice around
	// the selected task was rendered, which made the remaining plan impossible
	// to reach by scrolling. The viewport now owns scrolling for the full plan.
	m.planTaskLineOffsets = make([]int, 0, len(m.plan.Tasks))
	// Compute the prefix height once. Rejoining and measuring every previously
	// rendered line for each task made plan refresh O(n²), which was especially
	// noticeable while moving the selection through large plans.
	lineOffset := lipgloss.Height(strings.Join(lines, "\n"))
	for index, task := range m.plan.Tasks {
		m.planTaskLineOffsets = append(m.planTaskLineOffsets, lineOffset)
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
		lineOffset += lipgloss.Height(line)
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
		lines = append(lines, "", m.theme.assistant.Render("APPROVED DESIGN DECISIONS"))
		start := max(0, len(m.plan.Decisions)-3)
		for _, decision := range m.plan.Decisions[start:] {
			lines = append(lines, lipgloss.NewStyle().Width(width).Render("• "+decision.Decision))
		}
	}
	if len(m.plan.Amendments) > 0 {
		lines = append(lines, "", m.theme.assistant.Render("PLAN AMENDMENT HISTORY"))
		start := max(0, len(m.plan.Amendments)-3)
		for _, amendment := range m.plan.Amendments[start:] {
			lines = append(lines, lipgloss.NewStyle().Width(width).Render(fmt.Sprintf("r%d · %s", amendment.Revision, amendment.Summary)))
			lines = append(lines, lipgloss.NewStyle().Width(width).Foreground(lipgloss.Color("245")).Render("  Reason: "+amendment.Reason))
		}
	}
	navigationHint := "Tab focus  ·  mouse wheel scroll"
	if m.planFocus {
		navigationHint = "↑/↓ select  ·  Enter details  ·  PgUp/PgDn scroll  ·  Tab return"
	}
	lines = append(lines, "", m.theme.muted.Render(navigationHint))
	m.planViewport.SetContent(strings.Join(lines, "\n"))
}

func (m *Model) planLiveStatusLine() string {
	switch {
	case m.recovering:
		return m.theme.warning.Render("◷ Recovering durable checkpoint…")
	case m.hasPlanningDecision():
		if m.pendingPlanningRecommendation() != nil {
			return m.theme.warning.Render("◷ Waiting for recommendation decision")
		}
		return m.theme.warning.Render("◷ Waiting for final-plan approval")
	case m.workflow != nil && m.workflow.Stage == session.PlanningRecommendations:
		return m.theme.activityRun.Render("● Reviewing design recommendations")
	case m.workflow != nil && m.workflow.Stage == session.PlanningReadyForPlan:
		return m.theme.activityRun.Render("● Preparing final implementation plan")
	case m.workflow != nil && m.workflow.Stage == session.PlanningExecution && m.busy:
		elapsed := ""
		if !m.started.IsZero() {
			elapsed = " · " + time.Since(m.started).Round(time.Second).String()
		}
		return m.theme.activityRun.Render("● Executing approved plan" + elapsed)
	case m.pending != nil:
		return m.theme.warning.Render("◷ Waiting for tool approval")
	case m.busy:
		elapsed := ""
		if !m.started.IsZero() {
			elapsed = " · " + time.Since(m.started).Round(time.Second).String()
		}
		return m.theme.activityRun.Render("● Agent running" + elapsed)
	case m.workflow != nil && m.workflow.Stage == session.PlanningCompleted:
		return m.theme.activityOK.Render("✓ Planning workflow completed")
	case m.workflow != nil && m.workflow.Stage == session.PlanningCancelled:
		return m.theme.muted.Render("⊘ Planning workflow cancelled")
	case m.plan != nil && m.plan.Status == session.PlanPaused:
		return m.theme.warning.Render("Ⅱ Plan paused")
	case m.plan != nil && m.plan.Status == session.PlanCompleted:
		return m.theme.activityOK.Render("✓ Plan completed")
	case m.plan != nil && (m.plan.Status == session.PlanCancelled || m.plan.Status == session.PlanRejected):
		return m.theme.muted.Render("⊘ Plan not active")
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
	if !m.hasPlanPanel() {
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
	if m.planCursor < len(m.planTaskLineOffsets) {
		m.planViewport.EnsureVisible(m.planTaskLineOffsets[m.planCursor], 0, 0)
	}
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
