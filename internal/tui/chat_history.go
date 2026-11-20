package tui

import (
	"fmt"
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
	m.turnFailed = false
	m.turnCancelled = false

	if len(m.log) == 0 {
		m.log = append(m.log, m.theme.muted.Render("This session has no displayable chat messages yet."))
	}
	m.log = append(m.log, m.theme.muted.Render("Resumed session "+shortID(id)))
	if historyErr != nil {
		m.log = append(m.log, m.theme.warning.Render("The visible transcript was restored, but saved model context could not be loaded: ")+historyErr.Error())
	} else if len(historyMessages) == 0 {
		m.log = append(m.log, m.theme.muted.Render("No saved model context is available; the next turn will start without prior LLM context."))
	}

	m.refreshConversation()
	m.conversation.GotoBottom()
	m.resizeConversation()
	return nil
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
