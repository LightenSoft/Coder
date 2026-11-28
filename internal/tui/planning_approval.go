package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ubpat16/coder/internal/session"
)

type planningDecisionContinuation struct {
	sessionID string
}

const planningDecisionContinuationPrompt = `APPLICATION-TRIGGERED PLANNING CONTINUATION
A user decision has just been durably recorded in Coder's planning workflow. This is not a new user request. Continue from the durable workflow state; do not ask the user to repeat or confirm a decision that is already recorded.

First call planning_get and inspect the current stage and all recommendation decisions. Then take the next required workflow action immediately:
- If a recommendation is still pending, do not propose another one or claim it was accepted.
- If changes were requested, immediately submit the revised recommendation with replaces_id and incorporate the recorded feedback.
- If another material, independent design decision still needs review, propose that recommendation next. Do not repeat an accepted or rejected recommendation.
- Once no further material recommendation remains and at least one recommendation was accepted, call planning_finalize_recommendations, then create the final implementation plan with plan_create.
- If no recommendation was accepted, propose the next materially useful alternative; do not finalize an empty accepted design. If no useful alternative remains, explain the blocker and ask for the specific direction needed.
- If the workflow is ready_for_plan, create the final implementation plan now. Do not ask the user to instruct you to create it.
- If the final plan is approved and the workflow is in execution, retrieve the plan and begin the next eligible task.

The final implementation plan remains a separate approval gate. Do not modify workspace files or execute implementation commands before that final plan is accepted.`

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
			cmd := m.persistPlanningFeedback(feedback)
			m.endPlanningFeedback()
			return true, cmd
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
		return true, m.applyPlanningDecision(session.PlanningAccept, "")
	case "r":
		return true, m.applyPlanningDecision(session.PlanningReject, "")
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

func (m *Model) persistPlanningFeedback(feedback string) tea.Cmd {
	if m.sessions == nil {
		m.addLog(m.theme.warning.Render("Planning storage is unavailable; feedback was not saved."))
		return nil
	}
	return m.applyPlanningDecision(session.PlanningSuggestChanges, feedback)
}

func (m *Model) applyPlanningDecision(action session.PlanningDecisionAction, feedback string) tea.Cmd {
	if m.sessions == nil {
		m.addLog(m.theme.warning.Render("Planning storage is unavailable; decision was not saved."))
		return nil
	}
	continuation := &planningDecisionContinuation{sessionID: m.sessionID}
	if recommendation := m.pendingPlanningRecommendation(); recommendation != nil {
		workflow, err := m.sessions.DecideRecommendation(m.sessionID, recommendation.ID, action, feedback)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not save recommendation decision: ") + err.Error())
			return nil
		}
		m.workflow = &workflow
		m.addLog(fmt.Sprintf("Recommendation %s: %s.", recommendation.ID, action))
	} else if m.planAwaitingApproval() {
		plan, workflow, err := m.sessions.DecidePlanApproval(m.sessionID, action, feedback)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not save final-plan decision: ") + err.Error())
			return nil
		}
		m.plan, m.workflow = &plan, &workflow
		m.addLog(fmt.Sprintf("Final plan %s: %s.", plan.ID, action))
	} else {
		return nil
	}
	m.reloadPlanFromStore()
	m.refreshConversation()
	m.resizeConversation()

	// A live model request may already be blocked at planAwareModel's durable
	// approval gate. Let that run continue; finishTurn will detect the race
	// where it ends without taking the next workflow action. If the agent had
	// already finished, start a hidden application continuation immediately.
	if m.busy || m.recovering {
		m.pendingPlanningContinuation = continuation
		return nil
	}
	m.pendingPlanningContinuation = nil
	return m.startPlanningContinuation()
}

func (m *Model) startPlanningContinuation() tea.Cmd {
	if m.sessions == nil || m.engine == nil || m.sessionID == "" || m.busy || m.recovering {
		return nil
	}
	workflow, err := m.sessions.LoadPlanningWorkflow(m.sessionID)
	if err != nil {
		m.addLog(m.theme.warning.Render("Could not reload planning workflow after decision: ") + err.Error())
		return nil
	}
	plan, planErr := m.sessions.LoadPlan(m.sessionID)
	if planErr != nil && planErr != session.ErrPlanNotFound {
		m.addLog(m.theme.warning.Render("Could not reload implementation plan after decision: ") + planErr.Error())
		return nil
	}
	if !planningWorkflowNeedsContinuation(workflow, plan) {
		return nil
	}
	m.addLog(m.theme.muted.Render("Continuing the planning workflow from your recorded decision…"))
	return m.submitPlanningContinuation(planningDecisionContinuationPrompt)
}

func (m *Model) resumePendingPlanningDecision(failedOrCancelled bool) tea.Cmd {
	pending := m.pendingPlanningContinuation
	if pending == nil {
		return nil
	}
	m.pendingPlanningContinuation = nil
	if failedOrCancelled || pending.sessionID != m.sessionID || m.sessions == nil {
		return nil
	}
	workflow, err := m.sessions.LoadPlanningWorkflow(m.sessionID)
	if err != nil {
		m.addLog(m.theme.warning.Render("Could not reload planning workflow after the agent turn: ") + err.Error())
		return nil
	}
	plan, planErr := m.sessions.LoadPlan(m.sessionID)
	if planErr != nil && planErr != session.ErrPlanNotFound {
		m.addLog(m.theme.warning.Render("Could not reload implementation plan after the agent turn: ") + planErr.Error())
		return nil
	}
	if !planningWorkflowNeedsContinuation(workflow, plan) {
		return nil
	}
	if workflow.Stage == session.PlanningExecution && planHasInProgressTask(plan) {
		// The unblocked run already started an implementation task. A second
		// run would compete with the existing task execution.
		return nil
	}
	m.addLog(m.theme.muted.Render("The agent turn ended before advancing the planning workflow; continuing automatically…"))
	return m.submitPlanningContinuation(planningDecisionContinuationPrompt)
}

func planHasInProgressTask(plan *session.Plan) bool {
	if plan == nil {
		return false
	}
	for _, task := range plan.Tasks {
		if task.Status == session.TaskInProgress {
			return true
		}
	}
	return false
}

func planningWorkflowNeedsContinuation(workflow *session.PlanningWorkflow, plan *session.Plan) bool {
	if workflow == nil {
		return false
	}
	switch workflow.Stage {
	case session.PlanningRecommendations:
		for _, recommendation := range workflow.Recommendations {
			if recommendation.Status == session.RecommendationPending {
				return false
			}
		}
		return true
	case session.PlanningReadyForPlan:
		return true
	case session.PlanningExecution:
		return plan != nil && plan.Status == session.PlanActive
	default:
		return false
	}
}
