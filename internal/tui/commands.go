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
		m.addLog("Commands: /help /model /new /resume <id> /sessions /status /approvals /compact /plan /review /diff /init /config /clear /exit")
	case "status":
		m.addLog(fmt.Sprintf("Workspace: %s | Model: %s/%s | Session: %s | Iterations: configured in TOML", m.workspace, m.provider, m.modelName, m.sessionID))
	case "approvals":
		m.addLog("Approval policy: conservative. Every Bash, SSH, write_file, edit_file and apply_patch operation requires an individual approval.")
	case "model":
		if len(args) >= 2 {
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
		id, err := m.sessions.New(m.provider + "/" + m.modelName)
		if err != nil {
			m.addLog("Could not create session: " + err.Error())
			return nil
		}
		m.sessionID, m.historyCache = id, nil
		m.addLog("Started fresh session " + shortID(id))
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
			m.addLog(fmt.Sprintf("  %s  %s  %s", item.ID, item.CreatedAt.Local().Format("2006-01-02 15:04"), item.Model))
		}
		m.addLog("Use /resume <session-id> to continue one.")
	case "resume":
		if len(args) != 1 {
			m.addLog("Usage: /resume <session-id>")
			return nil
		}
		data, err := m.sessions.LoadHistory(args[0])
		if err != nil {
			m.addLog("Could not resume session: " + err.Error())
			return nil
		}
		if len(data) == 0 {
			m.addLog("That session has no saved Agentic history.")
			return nil
		}
		history, err := agentic.LoadHistory(data)
		if err != nil {
			m.addLog("Invalid session history: " + err.Error())
			return nil
		}
		m.sessionID, m.historyCache = args[0], history.Messages
		m.addLog("Resumed session " + shortID(args[0]))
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
	case "clear":
		m.log = nil
	case "exit", "quit":
		return tea.Quit
	default:
		m.addLog("Unknown command: /" + command + " — use /help.")
	}
	return nil
}
