package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ubpat16/coder/internal/session"
)

const defaultComposerPlaceholder = "Ask Coder to inspect, debug, or change your project…"

func (m *Model) pendingPlanningRecommendation() *session.PlanningRecommendation {
	if m.workflow == nil {
		return nil
	}
	for index := range m.workflow.Recommendations {
		if m.workflow.Recommendations[index].Status == session.RecommendationPending {
			return &m.workflow.Recommendations[index]
		}
	}
	return nil
}

func (m *Model) planAwaitingApproval() bool {
	return m.plan != nil && m.plan.Status == session.PlanAwaitingApproval
}

func (m *Model) hasPlanningDecision() bool {
	return m.pendingPlanningRecommendation() != nil || m.planAwaitingApproval()
}

func (m *Model) planningDecisionView() string {
	recommendation := m.pendingPlanningRecommendation()
	if recommendation == nil && !m.planAwaitingApproval() {
		return ""
	}

	var lines []string
	if recommendation != nil {
		lines = append(lines,
			m.theme.warning.Render("DESIGN RECOMMENDATION · AWAITING YOUR DECISION"),
			m.theme.assistant.Render(recommendation.Topic+" · "+recommendation.Title),
			lipgloss.NewStyle().Width(max(1, m.width-10)).Render(recommendation.Proposal),
			m.theme.muted.Render("Why: "+recommendation.Rationale),
		)
		if len(recommendation.Alternatives) > 0 {
			lines = append(lines, m.theme.muted.Render("Alternatives: "+strings.Join(recommendation.Alternatives, " · ")))
		}
		if len(recommendation.Impact) > 0 {
			lines = append(lines, m.theme.muted.Render("Impact: "+strings.Join(recommendation.Impact, " · ")))
		}
		if len(recommendation.AffectedAreas) > 0 {
			lines = append(lines, m.theme.muted.Render("Affected areas: "+strings.Join(recommendation.AffectedAreas, " · ")))
		}
	} else {
		completed, total, _ := planTaskCounts(m.plan)
		contentWidth := max(1, m.width-10)
		lines = append(lines,
			m.theme.warning.Render("FINAL IMPLEMENTATION PLAN · AWAITING YOUR APPROVAL"),
			m.theme.assistant.Render(m.plan.Title),
			lipgloss.NewStyle().Width(contentWidth).Render(m.plan.Objective),
			m.theme.muted.Render(fmt.Sprintf("%d implementation tasks · %d already verified", total, completed)),
		)
		if len(m.plan.Decisions) > 0 {
			lines = append(lines, m.theme.assistant.Render("APPROVED DESIGN DECISIONS"))
			const visibleDecisions = 4
			for index, decision := range m.plan.Decisions {
				if index >= visibleDecisions {
					lines = append(lines, m.theme.muted.Render(fmt.Sprintf("… and %d more decisions; use /plan to inspect all", len(m.plan.Decisions)-visibleDecisions)))
					break
				}
				lines = append(lines, lipgloss.NewStyle().Width(contentWidth).Render("• "+truncatePlanText(decision.Decision, max(1, contentWidth-2))))
			}
		}
		if m.workflow != nil && m.workflow.PlanFeedback != "" {
			lines = append(lines,
				m.theme.assistant.Render("YOUR PLAN FEEDBACK"),
				lipgloss.NewStyle().Width(contentWidth).Render(truncatePlanText(m.workflow.PlanFeedback, contentWidth)),
			)
		}
		if len(m.plan.Tasks) > 0 {
			lines = append(lines, m.theme.assistant.Render("IMPLEMENTATION TASKS"))
			const visibleTasks = 8
			for index, task := range m.plan.Tasks {
				if index >= visibleTasks {
					lines = append(lines, m.theme.muted.Render(fmt.Sprintf("… and %d more tasks; use Ctrl+P or /plan for the full breakdown", len(m.plan.Tasks)-visibleTasks)))
					break
				}
				marker := "○"
				if task.Status == session.TaskCompleted {
					marker = "✓"
				} else if task.Status == session.TaskInProgress {
					marker = "●"
				} else if task.Status == session.TaskBlocked {
					marker = "!"
				}
				detail := fmt.Sprintf("%s %s · %s", marker, task.ID, task.Title)
				if len(task.AcceptanceCriteria) > 0 {
					detail += fmt.Sprintf(" (%d acceptance criteria)", len(task.AcceptanceCriteria))
				}
				if len(task.DependsOn) > 0 {
					detail += " [depends: " + strings.Join(task.DependsOn, ", ") + "]"
				}
				lines = append(lines, lipgloss.NewStyle().Width(contentWidth).Render(truncatePlanText(detail, contentWidth)))
			}
			lines = append(lines, m.theme.muted.Render("Use Ctrl+P / /plan to inspect descriptions and acceptance criteria before deciding."))
		}

	}

	if m.planningFeedbackMode {
		lines = append(lines, m.theme.warning.Render("Describe the changes in the composer, then press Ctrl+S to submit · Esc to cancel"))
	} else {
		// Deliberately use a single joined control row. Keeping separators
		// explicit avoids the accidental extra whitespace that made the old
		// approval controls look like separated buttons.
		controls := strings.Join([]string{
			m.theme.activityOK.Render("[A] Accept"),
			m.theme.error.Render("[R] Reject"),
			m.theme.assistant.Render("[S] Suggest changes"),
		}, " | ")
		lines = append(lines, controls)
	}
	return m.theme.approval.Width(max(1, m.width-4)).Render(strings.Join(lines, "\n"))
}

// handlePlanningApprovalKey owns explicit planning decisions. Suggest-changes
// enters a feedback-only composer mode; the text is persisted with the
// decision and never sent as an unrelated user chat message.
func (m *Model) handlePlanningApprovalKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	key := msg.String()
	if m.planningFeedbackMode {
		switch key {
		case "esc":
			m.endPlanningFeedback()
			m.addLog(m.theme.muted.Render("Planning feedback cancelled."))
			m.resizeConversation()
			return true, nil
		case "ctrl+s":
			feedback := strings.TrimSpace(m.input.Value())
			if feedback == "" {
				m.addLog(m.theme.warning.Render("Describe the changes before submitting feedback."))
				return true, nil
			}
			m.persistPlanningFeedback(feedback)
			return true, nil
		default:
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			m.resizeConversation()
			return true, cmd
		}
	}
	if !m.hasPlanningDecision() {
		return false, nil
	}
	switch strings.ToLower(key) {
	case "a":
		m.applyPlanningDecision(session.PlanningAccept, "")
		return true, nil
	case "r":
		m.applyPlanningDecision(session.PlanningReject, "")
		return true, nil
	case "s":
		m.beginPlanningFeedback()
		return true, nil
	default:
		return false, nil
	}
}

func (m *Model) beginPlanningFeedback() {
	m.planningFeedbackMode = true
	m.input.Placeholder = "Describe the changes to this recommendation or plan…"
	m.input.Reset()
	m.input.Focus()
	m.addLog(m.theme.muted.Render("Planning feedback mode: describe what should change, then press Ctrl+S."))
	m.refreshConversation()
	m.resizeConversation()
}

func (m *Model) endPlanningFeedback() {
	m.planningFeedbackMode = false
	m.input.Placeholder = defaultComposerPlaceholder
	m.input.Reset()
	m.input.Focus()
	m.refreshConversation()
}

func (m *Model) persistPlanningFeedback(feedback string) {
	if m.sessions == nil {
		m.addLog(m.theme.warning.Render("Planning storage is unavailable; feedback was not saved."))
		m.endPlanningFeedback()
		return
	}
	m.applyPlanningDecision(session.PlanningSuggestChanges, feedback)
	m.endPlanningFeedback()
}

func (m *Model) applyPlanningDecision(action session.PlanningDecisionAction, feedback string) {
	if m.sessions == nil {
		m.addLog(m.theme.warning.Render("Planning storage is unavailable; decision was not saved."))
		return
	}
	if recommendation := m.pendingPlanningRecommendation(); recommendation != nil {
		workflow, err := m.sessions.DecideRecommendation(m.sessionID, recommendation.ID, action, feedback)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not save recommendation decision: ") + err.Error())
			return
		}
		m.workflow = &workflow
		m.addLog(fmt.Sprintf("Recommendation %s: %s.", recommendation.ID, action))
	} else if m.planAwaitingApproval() {
		plan, workflow, err := m.sessions.DecidePlanApproval(m.sessionID, action, feedback)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not save final-plan decision: ") + err.Error())
			return
		}
		m.plan, m.workflow = &plan, &workflow
		m.addLog(fmt.Sprintf("Final plan %s: %s.", plan.ID, action))
	}
	m.reloadPlanFromStore()
	m.refreshConversation()
	m.resizeConversation()
}
