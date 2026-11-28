package tui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/usage"
)

func (m *Model) handleCommand(line string) tea.Cmd {
	parts := strings.Fields(line)
	if len(parts) == 0 {
		return nil
	}
	command := strings.TrimPrefix(parts[0], "/")
	args := parts[1:]
	switch command {
	case "help":
		m.addLog("Commands: /help /model /new /continue /resume <number|id> /sessions /status /approvals /activity /compact /cost [today|month|providers|models|sessions|tasks|cache|export] [filters] /plan [show <task-id>|accept|reject|suggest|pause|resume|cancel|export|auto [on|off]] /review /diff /init /config /clear /clear-context /exit")
	case "status":
		m.addLog(fmt.Sprintf("Workspace: %s | Model: %s/%s | Session: %s | Iterations: configured in TOML", m.workspace, m.provider, m.modelName, m.sessionID))
	case "approvals":
		policy := strings.ToLower(strings.TrimSpace(m.approvalPolicy))
		if policy == "" || policy == "conservative" {
			policy = "balanced"
		}
		var commandPolicy string
		switch policy {
		case "strict":
			commandPolicy = "Every non-blocked Bash command requires explicit approval; the exact command allowlist is ignored. Clearly destructive or privilege-escalating commands are blocked."
		case "trusted":
			commandPolicy = "Simple literal single-command calls from the workspace working directory, including builds and tests, are auto-approved. Shell interpreters, network, package-management, remote, infrastructure, compound, and dynamic commands still require approval. Clearly destructive or privilege-escalating commands are blocked."
		default:
			commandPolicy = "Known low-risk read-only Bash commands are auto-approved; medium-risk and unknown commands require approval. Clearly destructive or privilege-escalating commands are blocked."
			if !m.autoApproveSafeCommands {
				commandPolicy = "All non-high-risk Bash commands require approval except exact allowlist entries and enabled development profiles. Clearly destructive or privilege-escalating commands are blocked."
			}
		}
		if m.autoApproveCommandCount > 0 && policy != "strict" {
			commandPolicy += fmt.Sprintf(" %d exact command(s) are additionally trusted by the workspace allowlist.", m.autoApproveCommandCount)
		}
		if len(m.autoApproveCommandProfiles) > 0 && policy != "strict" {
			commandPolicy += " Enabled development profiles: " + strings.Join(m.autoApproveCommandProfiles, ", ") + "."
		}
		if m.autoDetectCommandProfiles {
			commandPolicy += " Development profiles are detected from workspace project markers at startup; restart Coder after adding or removing markers."
		} else {
			commandPolicy += " Development profiles are manually configured in config.toml."
		}
		filePolicy := "All built-in file mutations require approval."
		if m.autoApproveFileMutations {
			filePolicy = "Built-in write_file, edit_file, apply_patch and move_file operations are auto-approved."
		}
		m.addLog("Approval policy: " + policy + ". " + commandPolicy + " " + filePolicy + " SSH commands always require approval.")
	case "model":
		if len(args) >= 2 {
			if m.busy || m.recovering {
				m.addLog("Cannot switch models while a turn or checkpoint recovery is active.")
				return nil
			}
			if m.switchModel == nil {
				m.addLog("Model switching is unavailable in this session.")
				return nil
			}
			provider, modelID := args[0], strings.Join(args[1:], " ")
			m.addLog("Connecting to " + provider + " / " + modelID + "…")
			return func() tea.Msg {
				engine, err := m.switchModel(provider, modelID)
				return switchResultMsg{engine: engine, provider: provider, model: modelID, err: err}
			}
		}
		m.addLog("Active model: " + m.provider + " / " + m.modelName)
		if len(m.available) == 0 {
			m.addLog("No local models discovered. Start LM Studio or Ollama, or switch directly with /model openai <model-id>.")
		} else {
			m.addLog("Discovered models:")
			for _, item := range m.available {
				m.addLog("  " + item)
			}
			m.addLog("Switch with /model lm_studio <model-id>, /model ollama <model-id>, or /model openai <model-id>.")
		}
	case "new":
		if m.busy || m.recovering || m.pending != nil || len(m.approvalQueue) > 0 {
			m.addLog("Cannot start a new session while a turn, recovery, or approval is active.")
			return nil
		}
		if closer, ok := m.engine.(SessionCloser); ok {
			if err := closer.CloseSession(m.appContext, m.currentConversationID()); err != nil {
				m.addLog("Could not release the current session: " + err.Error())
				return nil
			}
		}
		id, err := m.sessions.New(m.provider + "/" + m.modelName)
		if err != nil {
			m.addLog("Could not create session: " + err.Error())
			return nil
		}
		m.sessionID, m.conversationID, m.historyCache = id, id, nil
		m.sessionChoices = nil
		m.plan = nil
		m.pendingPlanningContinuation = nil
		m.planOpen = false
		m.planFocus = false
		m.planDetails = false
		m.planCursor = 0
		m.planSelectedTaskID = ""
		m.planCursorTouched = false
		m.reloadPlanFromStore()
		m.resizeConversation()
		m.log = nil
		m.resetActivity()
		m.addLog("Started fresh session " + shortID(id))
		m.refreshConversation()
	case "sessions":
		summaries, err := m.sessions.List()
		if err != nil {
			m.addLog("Could not list sessions: " + err.Error())
			return nil
		}
		if len(summaries) == 0 {
			m.sessionChoices = nil
			m.addLog("No saved sessions in this workspace.")
			return nil
		}
		m.sessionChoices = make([]string, len(summaries))
		m.addLog("Saved sessions (newest first):")
		for index, item := range summaries {
			m.sessionChoices[index] = item.ID
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = "Untitled session"
			}
			state := "saved"
			if item.Active {
				state = "current"
			}
			model := item.Model
			if model == "" {
				model = "unknown model"
			}
			m.addLog(fmt.Sprintf("  %d. %s", index+1, title))
			m.addLog(fmt.Sprintf("     %s · %s · %s", item.CreatedAt.Local().Format("2006-01-02 15:04"), model, state))
		}
		m.addLog("Type a number and press Ctrl+S to restore it, or use /resume <number|session-id>. /continue restores the current session.")
	case "continue":
		if m.busy || m.recovering || m.pending != nil || len(m.approvalQueue) > 0 {
			m.addLog("Cannot continue while a turn, recovery, or approval is active. Interrupt or finish the current turn first.")
			return nil
		}
		if len(args) != 0 {
			m.addLog("Usage: /continue")
			return nil
		}
		if err := m.restoreSession(m.sessionID); err != nil {
			m.addLog("Could not restore the current session: " + err.Error())
			return nil
		}
		if !m.hasPreviousTask() {
			m.addLog("There is no previous task in this session to continue.")
			return nil
		}
		return m.beginSessionRecovery(true)
	case "resume":
		if m.busy || m.recovering || m.pending != nil || len(m.approvalQueue) > 0 {
			m.addLog("Cannot resume another session while a turn, recovery, or approval is active. Interrupt or finish the current turn first.")
			return nil
		}
		if len(args) != 1 {
			m.addLog("Usage: /resume <number|session-id>")
			return nil
		}
		if m.sessions == nil {
			m.addLog("Session storage is unavailable.")
			return nil
		}
		selector := args[0]
		if index, parseErr := strconv.Atoi(selector); parseErr == nil {
			choices := m.sessionChoices
			if len(choices) == 0 {
				summaries, listErr := m.sessions.List()
				if listErr != nil {
					m.addLog("Could not resolve session number: " + listErr.Error())
					return nil
				}
				choices = make([]string, len(summaries))
				for i, item := range summaries {
					choices[i] = item.ID
				}
			}
			if index < 1 || index > len(choices) {
				m.addLog(fmt.Sprintf("Session number %d is out of range. Use /sessions to see available sessions.", index))
				return nil
			}
			selector = choices[index-1]
		}
		if err := m.restoreSession(selector); err != nil {
			m.addLog("Could not resume session: " + err.Error())
			return nil
		}
		m.sessionChoices = nil
		return m.beginSessionRecovery(false)
	case "compact":
		m.addLog("Hybrid context compaction is enabled. Older messages are summarized by Agentic when the conversation grows; the complete transcript remains in JSONL.")
	case "plan":
		return m.handlePlanCommand(args)
	case "cost":
		return m.handleCostCommand(args)
	case "review":
		return m.submit("Review the current workspace changes. Inspect git status and the diff, then report actionable issues with file and line references. Do not change files.")
	case "diff":
		return m.submit("Inspect the current workspace changes using the git_diff tool and summarize the diff. Do not modify files.")
	case "init":
		return m.submit("Inspect this repository and propose a concise AGENTS.md containing its architecture, language/tooling, build/test commands, conventions, and important constraints. Create the file only through the approval-gated file tool, and do not overwrite an existing AGENTS.md without first showing me its content and asking.")
	case "config":
		m.addLog("Configuration file: " + m.configPath)
		m.addLog("Edit this TOML file to set a default provider, endpoint, model and execution limits.")
	case "activity":
		m.activityOpen = !m.activityOpen
		m.refreshActivityViewport(true)
		m.resizeConversation()
	case "clear":
		m.log = nil
		m.refreshConversation()
	case "clear-context":
		if len(args) != 0 {
			m.addLog("Usage: /clear-context")
			return nil
		}
		m.clearConversationContext()
	case "exit", "quit":
		return tea.Quit
	default:
		m.addLog("Unknown command: /" + command + " — use /help.")
	}
	return nil
}

const continueFromCheckpointPrompt = "Continue the active task from durable state. Review the approved implementation plan, planning decisions, task progress, and current workspace state; use prior conversation history and execution checkpoints when they are available. Identify what remains incomplete and continue without repeating completed work. When conversation context has been reset, treat the approved plan, persisted task notes, and inspected workspace as authoritative rather than guessing at missing chat context. Treat operations whose outcomes were recorded as unknown as uncertain: inspect their effects before attempting them again."

func (m *Model) beginSessionRecovery(continueTask bool) tea.Cmd {
	recoverer, ok := m.engine.(SessionRecoverer)
	if !ok {
		m.addLog("Checkpoint recovery is unavailable for the active engine.")
		return nil
	}
	m.recovering = true
	m.refreshPlanViewport()
	m.addLog(m.theme.muted.Render("Recovering durable session state…"))
	m.refreshConversation()
	sessionID := m.sessionID
	conversationID := m.currentConversationID()
	ctx := session.WithID(m.appContext, sessionID)
	history := append([]agentic.Message(nil), m.history()...)
	return func() tea.Msg {
		messages, indeterminate, err := recoverer.RecoverSession(ctx, conversationID, history)
		return sessionRecoveredMsg{
			sessionID:     sessionID,
			messages:      messages,
			indeterminate: indeterminate,
			err:           err,
			continueTask:  continueTask,
		}
	}
}

func (m *Model) clearConversationContext() {
	if m.busy || m.recovering || m.pending != nil || len(m.approvalQueue) > 0 {
		m.addLog("Cannot clear conversation context while a turn, recovery, or approval is active. Finish or resolve it first.")
		return
	}
	if m.sessions == nil || m.sessionID == "" {
		m.addLog("Conversation context reset is unavailable because session storage is not configured.")
		return
	}

	previousConversationID := m.currentConversationID()
	conversationID, err := m.sessions.ResetConversation(m.sessionID)
	if err != nil {
		m.addLog(m.theme.warning.Render("Could not reset conversation context: ") + err.Error())
		return
	}

	// Persisting the generation marker is the reset commit point. Switch the
	// active ID before closing the old in-memory journal so a cleanup failure
	// cannot leave Coder pointing at a closed conversation.
	m.conversationID = conversationID
	var cleanupErr error
	if closer, ok := m.engine.(SessionCloser); ok {
		cleanupErr = closer.CloseSession(m.appContext, previousConversationID)
	}
	m.historyCache = nil
	m.log = nil
	m.streaming.Reset()
	m.thinking.Reset()
	m.stream = nil
	m.resetActivity()
	m.refreshConversation()
	m.addLog(m.theme.muted.Render("Conversation context cleared. The durable implementation plan, planning decisions, and task progress are preserved."))
	m.addLog(m.theme.muted.Render("A fresh model conversation will start on the next message. Use /continue to resume the active plan."))
	if cleanupErr != nil {
		m.addLog(m.theme.warning.Render("The old conversation journal could not be closed cleanly; it will remain inactive: ") + cleanupErr.Error())
	}
	m.refreshConversation()
	m.conversation.GotoBottom()
}

func (m *Model) handlePlanCommand(args []string) tea.Cmd {
	if len(args) == 0 {
		return m.showPlan("")
	}
	switch args[0] {
	case "show":
		if len(args) > 2 {
			m.addLog("Usage: /plan show [task-id]")
			return nil
		}
		taskID := ""
		if len(args) == 2 {
			taskID = args[1]
		}
		return m.showPlan(taskID)
	case "accept":
		if len(args) != 1 || !m.hasPlanningDecision() {
			m.addLog("There is no pending planning decision to accept.")
			return nil
		}
		return m.applyPlanningDecision(session.PlanningAccept, "")
	case "reject":
		if len(args) != 1 || !m.hasPlanningDecision() {
			m.addLog("There is no pending planning decision to reject.")
			return nil
		}
		return m.applyPlanningDecision(session.PlanningReject, "")
	case "suggest":
		if len(args) != 1 || !m.hasPlanningDecision() {
			m.addLog("There is no pending planning decision to suggest changes for.")
			return nil
		}
		m.beginPlanningFeedback()
		return nil
	case "pause", "resume", "cancel":
		if len(args) != 1 {
			m.addLog("Usage: /plan pause | /plan resume | /plan cancel")
			return nil
		}
		if m.busy || m.recovering {
			m.addLog("Pause, resume, or cancel the plan between agent turns.")
			return nil
		}
		if m.sessions == nil {
			m.addLog("Implementation plan storage is unavailable.")
			return nil
		}
		status := session.PlanPaused
		switch args[0] {
		case "resume":
			status = session.PlanActive
		case "cancel":
			status = session.PlanCancelled
		}
		plan, err := m.sessions.SetPlanStatus(m.sessionID, status)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not update plan status: ") + err.Error())
			return nil
		}
		m.plan = &plan
		m.planOpen = true
		m.refreshPlanViewport()
		m.resizeConversation()
		m.addLog(fmt.Sprintf("Implementation plan %q is now %s (revision %d).", plan.Title, plan.Status, plan.Revision))
		return nil
	case "export":
		if len(args) != 1 {
			m.addLog("Usage: /plan export")
			return nil
		}
		if m.sessions == nil {
			m.addLog("Implementation plan storage is unavailable.")
			return nil
		}
		path, err := m.sessions.ExportPlan(m.sessionID)
		if err != nil {
			m.addLog(m.theme.warning.Render("Could not export implementation plan: ") + err.Error())
			return nil
		}
		m.addLog("Implementation plan exported to " + path)
		return nil
	case "auto":
		if len(args) > 2 {
			m.addLog("Usage: /plan auto [on|off]")
			return nil
		}
		if len(args) == 1 {
			m.planning = !m.planning
		} else {
			switch args[1] {
			case "on":
				m.planning = true
			case "off":
				m.planning = false
			default:
				m.addLog("Usage: /plan auto [on|off]")
				return nil
			}
		}
		m.addLog(fmt.Sprintf("Automatic planning prompt: %t", m.planning))
		return nil
	default:
		m.addLog("Usage: /plan [show <task-id>|accept|reject|suggest|pause|resume|cancel|export|auto [on|off]]")
		return nil
	}
}

func (m *Model) showPlan(taskID string) tea.Cmd {
	if m.sessions == nil {
		m.addLog("Planning storage is unavailable.")
		return nil
	}
	workflow, workflowErr := m.sessions.LoadPlanningWorkflow(m.sessionID)
	if workflowErr != nil && !errors.Is(workflowErr, session.ErrPlanningNotFound) {
		m.addLog(m.theme.warning.Render("Could not load planning workflow: ") + workflowErr.Error())
		return nil
	}
	plan, planErr := m.sessions.LoadPlan(m.sessionID)
	if planErr != nil && !errors.Is(planErr, session.ErrPlanNotFound) {
		m.addLog(m.theme.warning.Render("Could not load implementation plan: ") + planErr.Error())
		return nil
	}
	if errors.Is(planErr, session.ErrPlanNotFound) {
		plan = nil
	}
	m.workflow, m.plan = workflow, plan
	if !m.hasPlanPanel() {
		m.addLog("No planning workflow or implementation plan exists for this session. Ask Coder to start planning for a multi-step task.")
		return nil
	}
	m.planOpen = true
	if plan == nil {
		m.refreshPlanViewport()
		m.resizeConversation()
		m.addLog(fmt.Sprintf("Planning workflow: %s | %s | revision %d", workflow.Stage, workflow.Objective, workflow.Revision))
		for _, recommendation := range workflow.Recommendations {
			m.addLog(fmt.Sprintf("  %s  %s  [%s]", recommendation.ID, recommendation.Title, recommendation.Status))
		}
		if m.hasPlanningDecision() {
			m.addLog("Decision required: [A] accept · [R] reject · [S] suggest changes")
		}
		return nil
	}

	if taskID != "" {
		for index, task := range plan.Tasks {
			if task.ID != taskID {
				continue
			}
			m.planCursor = index
			m.planSelectedTaskID = task.ID
			m.planCursorTouched = true
			m.planDetails = true
			m.refreshPlanViewport()
			m.resizeConversation()
			m.addLog(fmt.Sprintf("%s — %s [%s]", task.ID, task.Title, task.Status))
			if task.Description != "" {
				m.addLog(task.Description)
			}
			if len(task.DependsOn) > 0 {
				m.addLog("Depends on: " + strings.Join(task.DependsOn, ", "))
			}
			for _, criterion := range task.AcceptanceCriteria {
				m.addLog("  - " + criterion)
			}
			if task.Notes != "" {
				m.addLog("Notes: " + task.Notes)
			}
			if len(task.AffectedFiles) > 0 {
				m.addLog("Affected files: " + strings.Join(task.AffectedFiles, ", "))
			}
			if task.Verification != "" {
				m.addLog("Verification: " + task.Verification)
			}
			return nil
		}
		m.planDetails = false
		m.refreshPlanViewport()
		m.resizeConversation()
		m.addLog("Unknown plan task: " + taskID)
		return nil
	}

	if !m.planCursorTouched {
		m.planCursor = preferredPlanTask(plan)
	}
	m.planDetails = false
	m.refreshPlanViewport()
	m.resizeConversation()
	completed, total := 0, len(plan.Tasks)
	for _, task := range plan.Tasks {
		if task.Status == session.TaskCompleted {
			completed++
		}
	}
	m.addLog(fmt.Sprintf("Implementation plan: %s | %s | revision %d | %d/%d tasks complete", plan.Title, plan.Status, plan.Revision, completed, total))
	m.addLog(plan.Objective)
	for _, task := range plan.Tasks {
		marker := " "
		switch task.Status {
		case session.TaskCompleted:
			marker = "✓"
		case session.TaskInProgress:
			marker = "▶"
		case session.TaskBlocked:
			marker = "!"
		}
		m.addLog(fmt.Sprintf("%s %s  %s  [%s]", marker, task.ID, task.Title, task.Status))
	}
	if len(plan.Decisions) > 0 {
		m.addLog("Recent decisions:")
		start := max(0, len(plan.Decisions)-5)
		for _, decision := range plan.Decisions[start:] {
			m.addLog("  - " + decision.Decision + " — " + decision.Rationale)
		}
	}
	m.addLog("Use /plan show <task-id> for task details, /plan pause/resume to control execution, /plan cancel to retire this plan, or /plan export for a Markdown snapshot.")
	return nil
}

func (m *Model) handleCostCommand(args []string) tea.Cmd {
	if m.costService == nil {
		m.addLog(m.theme.warning.Render("Cost tracking is unavailable. Check the usage database beside the active config and the application logs."))
		return nil
	}

	filter := usage.Filter{}
	dimension := "model"
	globalScope := false
	export := false
	sessionSpecified := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "today":
			now := time.Now().In(time.Local)
			filter.From = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
			globalScope = true
		case "month":
			now := time.Now().In(time.Local)
			filter.From = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
			globalScope = true
		case "providers":
			dimension, globalScope = "provider", true
		case "models":
			dimension, globalScope = "model", true
		case "sessions":
			dimension, globalScope = "session", true
		case "tasks":
			dimension, globalScope = "task", true
		case "cache":
			dimension, globalScope = "cache", true
		case "export":
			export, globalScope = true, true
		default:
			name, value, hasValue := strings.Cut(arg, "=")
			if !strings.HasPrefix(name, "--") {
				m.addLog("Usage: /cost [today|month|providers|models|sessions|tasks|cache|export] [--from YYYY-MM-DD] [--to YYYY-MM-DD] [--provider name] [--model id] [--session id] [--task id]")
				return nil
			}
			if !hasValue {
				if i+1 >= len(args) {
					m.addLog("Missing value for " + name)
					return nil
				}
				i++
				value = args[i]
			}
			value = strings.TrimSpace(value)
			if value == "" {
				m.addLog("A non-empty value is required for " + name + ".")
				return nil
			}
			switch name {
			case "--from":
				date, err := time.ParseInLocation("2006-01-02", value, time.Local)
				if err != nil {
					m.addLog("Invalid --from date; use YYYY-MM-DD.")
					return nil
				}
				filter.From = date
				globalScope = true
			case "--to":
				date, err := time.ParseInLocation("2006-01-02", value, time.Local)
				if err != nil {
					m.addLog("Invalid --to date; use YYYY-MM-DD.")
					return nil
				}
				filter.Until = date.AddDate(0, 0, 1)
				globalScope = true
			case "--provider":
				filter.Provider = value
			case "--model":
				filter.Model = value
			case "--session":
				filter.SessionID, sessionSpecified = value, true
			case "--task":
				filter.TaskID = value
			default:
				m.addLog("Unknown cost filter: " + name)
				return nil
			}
		}
	}
	if !globalScope && !sessionSpecified {
		filter.SessionID = m.sessionID
	}
	if !filter.From.IsZero() && !filter.Until.IsZero() && !filter.From.Before(filter.Until) {
		m.addLog("The --from date must be on or before the --to date.")
		return nil
	}
	m.costFilter = filter
	m.costDimension = dimension

	service := m.costService
	ctx := m.appContext
	if export {
		exportDir := m.costExportDir
		if exportDir == "" {
			exportDir = filepath.Join(filepath.Dir(m.configPath), "exports")
		}
		filename := "usage-" + time.Now().Format("20060102-150405.000000000") + ".csv"
		path := filepath.Join(exportDir, filename)
		return func() tea.Msg {
			if err := os.MkdirAll(exportDir, 0o700); err != nil {
				return costExportMsg{err: err}
			}
			if err := os.Chmod(exportDir, 0o700); err != nil {
				return costExportMsg{err: err}
			}
			file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return costExportMsg{err: err}
			}
			exportErr := service.ExportCSV(ctx, filter, file)
			closeErr := file.Close()
			if exportErr != nil {
				_ = os.Remove(path)
				return costExportMsg{err: exportErr}
			}
			if closeErr != nil {
				_ = os.Remove(path)
				return costExportMsg{err: closeErr}
			}
			return costExportMsg{path: path}
		}
	}

	m.costView = true
	m.costReport = nil
	m.conversation.SetContent(m.costExplorerView())
	m.conversation.GotoTop()
	return func() tea.Msg {
		report, err := service.Report(ctx, filter)
		return costReportMsg{report: report, dimension: dimension, err: err}
	}
}
