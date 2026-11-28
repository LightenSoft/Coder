package tui

import (
	"fmt"
	"strconv"
	"strings"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

// restoreSession restores the visible transcript from session journal records
// and the LLM protocol history from Agentic's separate serialized history.
// Presentation messages are never reconstructed into, or appended to, the
// model history.
func (m *Model) restoreSession(id string) error {
	if m.sessions == nil {
		return fmt.Errorf("session storage is unavailable")
	}

	transcript, err := m.sessions.LoadTranscript(id)
	if err != nil {
		return fmt.Errorf("load session transcript: %w", err)
	}
	if id != m.sessionID {
		if closer, ok := m.engine.(SessionCloser); ok {
			if err := closer.CloseSession(m.appContext, m.currentConversationID()); err != nil {
				return fmt.Errorf("close current Agentic session: %w", err)
			}
		}
	}
	if err := m.sessions.MarkActive(id); err != nil {
		return fmt.Errorf("make session current: %w", err)
	}
	m.sessionChoices = nil

	var historyMessages []agentic.Message
	historyData, historyErr := m.sessions.LoadHistory(id)
	if historyErr == nil && len(historyData) > 0 {
		history, loadErr := agentic.LoadHistory(historyData)
		if loadErr != nil {
			historyErr = fmt.Errorf("decode Agentic history: %w", loadErr)
		} else {
			historyMessages = history.Messages
		}
	}

	m.sessionID = id
	m.conversationID = id
	if conversationID, loadErr := m.sessions.LoadConversationID(id); loadErr == nil {
		m.conversationID = conversationID
	}
	m.plan = nil
	m.workflow = nil
	m.pendingPlanningContinuation = nil
	m.planOpen = false
	m.planFocus = false
	m.planDetails = false
	m.planCursor = 0
	m.planSelectedTaskID = ""
	m.planCursorTouched = false
	m.reloadPlanFromStore()
	m.resizeConversation()
	m.historyCache = historyMessages
	m.log = m.restoreTranscriptLines(transcript, historyMessages)
	m.resetActivity()
	m.pending = nil
	m.approvalQueue = nil
	m.streaming.Reset()
	m.thinking.Reset()
	m.stream = nil
	m.turnCtx = nil
	m.cancelTurn = nil
	m.busy = false
	m.recovering = false
	m.turnFailed = false
	m.turnCancelled = false

	if len(m.log) == 0 {
		m.log = append(m.log, m.theme.muted.Render("This session has no displayable chat messages yet."))
	}
	m.log = append(m.log, m.theme.muted.Render("Resumed session "+shortID(id)))
	_, hasHarnessRecovery := m.engine.(SessionRecoverer)
	if historyErr != nil && !hasHarnessRecovery {
		m.log = append(m.log, m.theme.warning.Render("The visible transcript was restored, but saved model context could not be loaded: ")+historyErr.Error())
	} else if len(historyMessages) == 0 && !hasHarnessRecovery {
		m.log = append(m.log, m.theme.muted.Render("No saved model context is available; the next turn will start without prior LLM context."))
	}

	m.refreshConversation()
	m.conversation.GotoBottom()
	m.resizeConversation()
	return nil
}

// continuationPrompt normally relies on the recovered Agentic transcript. A
// crash can occur after Coder durably records the user's request but before
// the harness accepts its first checkpoint (for example, during model
// preflight). In that case, include the latest missing request from Coder's
// display transcript so /continue still has a concrete task to resume.
func (m *Model) continuationPrompt() string {
	prompt := continueFromCheckpointPrompt
	if m.sessions == nil {
		return prompt
	}
	if workflow, err := m.sessions.LoadPlanningWorkflow(m.sessionID); err == nil {
		switch workflow.Stage {
		case session.PlanningRecommendations:
			prompt += "\nA durable recommendation-first planning workflow is active. Call planning_get. If a recommendation is actually pending, wait for that decision. Otherwise continue immediately from persisted decisions: submit any required replacement, propose the next material alternative if none was accepted, or, when no further material recommendation remains and at least one was accepted, call planning_finalize_recommendations and plan_create. Never ask the user to repeat or confirm a recorded decision. Do not implement anything before the final plan is separately approved."
		case session.PlanningReadyForPlan:
			prompt += "\nAll design recommendations have been reviewed. Call planning_get and create the final implementation plan immediately from accepted recommendations and feedback; do not wait for another instruction to create it. The final plan must receive separate user approval before implementation."
		case session.PlanningAwaitingPlanApproval:
			prompt += "\nThe final implementation plan is awaiting user approval. Call planning_get and plan_get for context, then wait. Do not execute or modify files."
		case session.PlanningExecution:
			prompt += "\nThe final implementation plan has been approved. Call planning_get and plan_get, reconcile the in-progress task against the workspace and execution journal, and continue. If a material scope or architecture change is required, stop before making it, explain the deviation, and wait for explicit user direction."
		}
	}
	if plan, err := m.sessions.LoadPlan(m.sessionID); err == nil {
		if plan.Status == session.PlanActive {
			prompt += "\nA durable implementation plan is active. Call plan_get, reconcile the in-progress task against the workspace and execution journal, and continue the existing plan. Do not recreate it or mark work complete without verification."
		} else if plan.Status == session.PlanPaused {
			prompt += "\nThe durable implementation plan is paused. Do not resume implementation until the user explicitly runs /plan resume. You may summarize its current state and wait."
		} else if plan.Status == session.PlanAwaitingApproval {
			prompt += "\nThe final implementation plan is awaiting explicit approval. Do not implement anything until the user accepts it."
		}
	}
	transcript, err := m.sessions.LoadTranscript(m.sessionID)
	if err != nil {
		return prompt
	}

	latestTaskIndex := -1
	for index := len(transcript.Records) - 1; index >= 0; index-- {
		record := transcript.Records[index]
		if record.Type != "user" || strings.TrimSpace(record.Content) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(record.Content), continueFromCheckpointPrompt) {
			continue
		}
		latestTaskIndex = index
		break
	}
	if latestTaskIndex < 0 {
		return prompt
	}

	latestTask := strings.TrimSpace(transcript.Records[latestTaskIndex].Content)
	for _, message := range m.historyCache {
		if message.Role == agentic.RoleUser && strings.TrimSpace(message.GetTextContent()) == latestTask {
			return prompt
		}
	}

	// The model history does not contain this last request. Carry it over as
	// quoted context, not as an instruction to repeat already completed work.
	var lastAssistant string
	lastAssistantStatus := ""
	for _, record := range transcript.Records[latestTaskIndex+1:] {
		if record.Type == "user" && !strings.HasPrefix(strings.TrimSpace(record.Content), continueFromCheckpointPrompt) {
			break
		}
		if record.Type == "assistant" && strings.TrimSpace(record.Content) != "" {
			lastAssistant = strings.TrimSpace(record.Content)
			lastAssistantStatus = record.Status
		}
	}

	prompt += "\n\nThe latest task is present in Coder's durable display transcript but is missing from the recovered model history. Treat it as the task to resume, inspect the workspace before acting, and do not repeat steps that are already complete.\n"
	prompt += "Original user request (JSON-encoded): " + strconv.Quote(latestTask)
	if lastAssistant != "" {
		status := lastAssistantStatus
		if status == "" {
			status = "saved"
		}
		prompt += "\nLast visible assistant response (" + status + ", JSON-encoded): " + strconv.Quote(lastAssistant)
	}
	return prompt
}

func (m *Model) hasPreviousTask() bool {
	if len(m.historyCache) > 0 {
		for _, message := range m.historyCache {
			if message.Role == agentic.RoleUser && strings.TrimSpace(message.GetTextContent()) != "" {
				return true
			}
		}
	}
	if m.sessions == nil {
		return false
	}
	if workflow, err := m.sessions.LoadPlanningWorkflow(m.sessionID); err == nil && workflow.Stage != session.PlanningCompleted && workflow.Stage != session.PlanningCancelled {
		return true
	}
	if plan, err := m.sessions.LoadPlan(m.sessionID); err == nil && plan.Status == session.PlanActive {
		for _, task := range plan.Tasks {
			if task.Status == session.TaskInProgress || task.Status == session.TaskPending {
				return true
			}
		}
	}
	transcript, err := m.sessions.LoadTranscript(m.sessionID)
	if err != nil {
		return false
	}
	for _, record := range transcript.Records {
		if record.Type == "user" && strings.TrimSpace(record.Content) != "" {
			return true
		}
	}
	return false
}

// applyRecoveredHistory refreshes the legacy history cache from the harness's
// authoritative journal. If recovery completed a user turn whose display
// transcript was interrupted, it appends that final answer exactly once.
func (m *Model) applyRecoveredHistory(messages []agentic.Message) {
	if len(messages) == 0 {
		return
	}
	m.historyCache = append([]agentic.Message(nil), messages...)

	data, err := agentic.NewHistory(messages...).SaveJSON()
	if err == nil && m.sessions != nil {
		err = m.sessions.SaveHistory(m.sessionID, data)
	}
	if err != nil {
		m.addLog(m.theme.warning.Render("Recovered model history could not be mirrored to the legacy session cache: ") + err.Error())
	}
	if m.sessions == nil {
		return
	}

	transcript, err := m.sessions.LoadTranscript(m.sessionID)
	if err != nil {
		m.addLog(m.theme.warning.Render("Recovered display transcript could not be checked: ") + err.Error())
		return
	}
	lastUserRecord, lastAssistantRecord := -1, -1
	for index, record := range transcript.Records {
		switch record.Type {
		case "user":
			lastUserRecord = index
		case "assistant":
			lastAssistantRecord = index
		}
	}
	if lastUserRecord < 0 || lastAssistantRecord > lastUserRecord {
		return
	}

	lastUserMessage := -1
	for index := range messages {
		if messages[index].Role == agentic.RoleUser {
			lastUserMessage = index
		}
	}
	if lastUserMessage < 0 {
		return
	}
	response := ""
	for _, message := range messages[lastUserMessage+1:] {
		if message.Role != agentic.RoleAssistant || len(message.GetToolUses()) > 0 {
			continue
		}
		if content := strings.TrimSpace(message.GetTextContent()); content != "" {
			response = content
		}
	}
	if response == "" {
		return
	}
	if err := m.sessions.Append(m.sessionID, session.Record{Type: "assistant", Content: response, Status: "complete"}); err != nil {
		m.addLog(m.theme.warning.Render("Recovered answer could not be added to the display transcript: ") + err.Error())
		return
	}
	m.appendAssistantTranscript(response, false)
}

func (m *Model) restoreTranscriptLines(transcript session.Transcript, history []agentic.Message) []string {
	// Sessions created by this version declare that user/assistant journal
	// records are the authoritative, complete display transcript. Older
	// sessions fall back to Agentic history because they did not persist
	// assistant display text separately.
	if transcript.Version >= session.CurrentTranscriptVersion {
		var lines []string
		for _, record := range transcript.Records {
			switch record.Type {
			case "user":
				lines = append(lines, m.renderUserTranscript(record.Content)...)
			case "assistant":
				lines = append(lines, m.renderAssistantLines(record.Content, record.Status == "partial")...)
			}
		}
		return lines
	}

	// Older sessions did not store assistant display text separately. Rebuild
	// what is available from Agentic's history and hide system/tool protocol
	// messages so execution details remain confined to the Activity panel.
	lines := m.renderAgenticHistory(history)
	if len(lines) > 0 {
		return lines
	}

	// A session interrupted before its first response can still have a durable
	// user prompt record even though no Agentic snapshot was committed.
	for _, record := range transcript.Records {
		if record.Type == "user" {
			lines = append(lines, m.renderUserTranscript(record.Content)...)
		}
	}
	return lines
}

func (m *Model) renderAgenticHistory(messages []agentic.Message) []string {
	var lines []string
	for _, message := range messages {
		content := strings.TrimSpace(message.GetTextContent())
		if content == "" {
			continue
		}
		switch message.Role {
		case agentic.RoleUser:
			lines = append(lines, m.renderUserTranscript(content)...)
		case agentic.RoleAssistant:
			lines = append(lines, m.renderAssistantLines(content, false)...)
		}
	}
	return lines
}

func (m *Model) renderUserTranscript(content string) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	parts := strings.Split(content, "\n")
	lines := []string{m.theme.user.Render("You") + "  " + parts[0]}
	if len(parts) > 1 {
		lines = append(lines, parts[1:]...)
	}
	return lines
}

func (m *Model) renderAssistantLines(content string, partial bool) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	label := m.theme.assistant.Render("Coder")
	if partial {
		label = m.theme.warning.Render("Coder · partial")
	}
	rendered, err := m.renderMarkdown(content, m.width-6)
	if err != nil {
		rendered = content
	}
	lines := []string{label}
	lines = append(lines, strings.Split(strings.Trim(rendered, "\n"), "\n")...)
	return lines
}

func (m *Model) appendAssistantTranscript(content string, partial bool) {
	m.log = append(m.log, m.renderAssistantLines(content, partial)...)
	m.refreshConversation()
}

func (m *Model) appendUserTranscript(content string) {
	m.log = append(m.log, m.renderUserTranscript(content)...)
	m.refreshConversation()
}
