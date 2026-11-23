package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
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
		m.addLog("Commands: /help /model /new /continue /resume <id> /sessions /status /approvals /activity /compact /plan [show <task-id>|pause|resume|cancel|export|auto [on|off]] /review /diff /init /config /clear /exit")
	case "status":
		m.addLog(fmt.Sprintf("Workspace: %s | Model: %s/%s | Session: %s | Iterations: configured in TOML", m.workspace, m.provider, m.modelName, m.sessionID))
	case "approvals":
		m.addLog("Approval policy: conservative. Every Bash, SSH, write_file, edit_file and apply_patch operation requires an individual approval.")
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
			m.addLog("No local models discovered. Start LM Studio's local server or Ollama, then restart Coder.")
		} else {
			m.addLog("Discovered models:")
			for _, item := range m.available {
				m.addLog("  " + item)
			}
			m.addLog("Switch with /model lm_studio <model-id> or /model ollama <model-id>.")
		}
	case "new":
		if m.busy || m.recovering || m.pending != nil || len(m.approvalQueue) > 0 {
			m.addLog("Cannot start a new session while a turn, recovery, or approval is active.")
			return nil
		}
		if closer, ok := m.engine.(SessionCloser); ok {
			if err := closer.CloseSession(m.appContext, m.sessionID); err != nil {
				m.addLog("Could not release the current session: " + err.Error())
				return nil
			}
		}
		id, err := m.sessions.New(m.provider + "/" + m.modelName)
		if err != nil {
			m.addLog("Could not create session: " + err.Error())
			return nil
		}
		m.sessionID, m.historyCache = id, nil
		m.plan = nil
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
			m.addLog("No saved sessions in this workspace.")
			return nil
		}
		m.addLog("Saved sessions (newest first):")
		for _, item := range summaries {
			state := "saved"
			if item.Active {
				state = "current"
			}
			m.addLog(fmt.Sprintf("  %s  %s  %s  [%s]", item.ID, item.CreatedAt.Local().Format("2006-01-02 15:04"), item.Model, state))
		}
		m.addLog("Use /continue for the current workspace session, or /resume <session-id> for another saved session.")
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
			m.addLog("Usage: /resume <session-id>")
			return nil
		}
		if err := m.restoreSession(args[0]); err != nil {
			m.addLog("Could not resume session: " + err.Error())
			return nil
		}
		return m.beginSessionRecovery(false)
	case "compact":
		m.addLog("Hybrid context compaction is enabled. Older messages are summarized by Agentic when the conversation grows; the complete transcript remains in JSONL.")
	case "plan":
		return m.handlePlanCommand(args)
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
	case "exit", "quit":
		return tea.Quit
	default:
		m.addLog("Unknown command: /" + command + " — use /help.")
	}
	return nil
}

const continueFromCheckpointPrompt = "Continue the previous task from its latest durable checkpoint. Review the original request, conversation history, and current workspace state. Identify what remains incomplete and continue from there without repeating completed work. Treat operations whose outcomes were recorded as unknown as uncertain: inspect their effects before attempting them again."

func (m *Model) beginSessionRecovery(continueTask bool) tea.Cmd {
	recoverer, ok := m.engine.(SessionRecoverer)
	if !ok {
		m.addLog("Checkpoint recovery is unavailable for the active engine.")
		return nil
	}
	m.recovering = true
	m.refreshPlanViewport()
	m.addLog(m.theme.muted.Render("Recovering the latest durable checkpoint…"))
	m.refreshConversation()
	sessionID := m.sessionID
	history := append([]agentic.Message(nil), m.history()...)
	return func() tea.Msg {
		messages, indeterminate, err := recoverer.RecoverSession(m.appContext, sessionID, history)
		return sessionRecoveredMsg{
			sessionID:     sessionID,
			messages:      messages,
			indeterminate: indeterminate,
			err:           err,
			continueTask:  continueTask,
		}
	}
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
		m.addLog("Usage: /plan [show <task-id>|pause|resume|cancel|export|auto [on|off]]")
		return nil
	}
}

func (m *Model) showPlan(taskID string) tea.Cmd {
	if m.sessions == nil {
		m.addLog("Implementation plan storage is unavailable.")
		return nil
	}
	plan, err := m.sessions.LoadPlan(m.sessionID)
	if err != nil {
		if errors.Is(err, session.ErrPlanNotFound) {
			m.addLog("No implementation plan exists for this session. Ask Coder to create one for multi-step work.")
		} else {
			m.addLog(m.theme.warning.Render("Could not load implementation plan: ") + err.Error())
		}
		return nil
	}
	m.plan = plan
	m.planOpen = true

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
