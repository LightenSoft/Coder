package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	agentic "github.com/regularkevvv/agentic"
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
		m.addLog("Commands: /help /model /new /continue /resume <id> /sessions /status /approvals /activity /compact /plan /review /diff /init /config /clear /exit")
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
		m.planning = !m.planning
		m.addLog(fmt.Sprintf("Automatic planning prompt: %t", m.planning))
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
