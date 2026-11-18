package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/session"
)

type ChatEngine interface {
	RunStream(context.Context, string, []agentic.Message) (*agentic.StreamResult, error)
}

type Switcher func(provider, modelID string) (ChatEngine, error)

type Options struct {
	Engine              ChatEngine
	Broker              *approval.Broker
	Sessions            *session.Store
	SessionID           string
	Workspace           string
	Provider            string
	Model               string
	ConfigPath          string
	Available           []string
	SwitchModel         Switcher
	Planning            bool
	Verbose             bool
	CompactToolActivity bool
}

type Model struct {
	engine      ChatEngine
	broker      *approval.Broker
	sessions    *session.Store
	sessionID   string
	workspace   string
	provider    string
	modelName   string
	configPath  string
	available   []string
	switchModel Switcher

	input               textarea.Model
	width               int
	height              int
	log                 []string
	streaming           strings.Builder
	stream              *agentic.StreamResult
	turnCtx             context.Context
	cancelTurn          context.CancelFunc
	pending             *approval.Request
	approvalQueue       []approval.Request
	showDetails         bool
	busy                bool
	planning            bool
	verbose             bool
	compactToolActivity bool
	started             time.Time
	historyCache        []agentic.Message
}

type streamReadyMsg struct {
	stream *agentic.StreamResult
	err    error
}
type streamEventMsg struct {
	event agentic.StreamEvent
	ok    bool
}
type (
	approvalMsg     struct{ request approval.Request }
	switchResultMsg struct {
		engine          ChatEngine
		provider, model string
		err             error
	}
)

var (
	titleStyle     = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	userStyle      = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42"))
	assistantStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81"))
	mutedStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("243"))
	warningStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	borderStyle    = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("240")).Padding(0, 1)
)

func New(opts Options) *Model {
	input := textarea.New()
	input.Prompt = "› "
	input.Placeholder = "Ask Coder to inspect, debug, or change your project…"
	input.ShowLineNumbers = false
	input.MinHeight = 3
	input.MaxHeight = 6
	input.DynamicHeight = true
	input.Focus()
	m := &Model{
		engine: opts.Engine, broker: opts.Broker, sessions: opts.Sessions,
		sessionID: opts.SessionID, workspace: opts.Workspace,
		provider: opts.Provider, modelName: opts.Model, configPath: opts.ConfigPath,
		available: opts.Available, switchModel: opts.SwitchModel, input: input,
		planning: opts.Planning, verbose: opts.Verbose,
		compactToolActivity: opts.CompactToolActivity,
	}
	m.addLog(titleStyle.Render("Coder") + "  " + mutedStyle.Render("local-first engineering agent"))
	m.addLog(mutedStyle.Render("Workspace: " + opts.Workspace))
	m.addLog(mutedStyle.Render("Model: " + opts.Provider + " / " + opts.Model))
	m.addLog(mutedStyle.Render("Approval: per operation · Shell and file mutations require approval"))
	m.addLog(mutedStyle.Render("Enter adds a line · Ctrl+S sends · Esc interrupts · /help lists commands"))
	return m
}

func (m *Model) Init() tea.Cmd { return waitApproval(m.broker) }

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.width < 40 {
			m.width = 40
		}
		m.input.SetWidth(m.width - 4)
		return m, nil
	case approvalMsg:
		if m.pending == nil {
			m.activateApproval(msg.request)
		} else {
			m.approvalQueue = append(m.approvalQueue, msg.request)
		}
		return m, waitApproval(m.broker)
	case streamReadyMsg:
		if msg.err != nil {
			m.busy = false
			m.addLog(warningStyle.Render("Agent error: ") + msg.err.Error())
			if m.cancelTurn != nil {
				m.cancelTurn()
			}
			m.cancelTurn = nil
			return m, nil
		}
		m.stream = msg.stream
		return m, waitStream(msg.stream.Events)
	case streamEventMsg:
		if !msg.ok {
			return m, m.finishTurn()
		}
		m.handleStreamEvent(msg.event)
		if m.stream != nil {
			return m, waitStream(m.stream.Events)
		}
		return m, nil
	case switchResultMsg:
		if msg.err != nil {
			m.addLog(warningStyle.Render("Model switch failed: ") + msg.err.Error())
			return m, nil
		}
		m.engine, m.provider, m.modelName = msg.engine, msg.provider, msg.model
		m.addLog("Active model changed to " + msg.provider + " / " + msg.model)
		_ = m.sessions.Append(m.sessionID, session.Record{Type: "model", Model: msg.provider + "/" + msg.model})
		return m, nil
	case tea.KeyPressMsg:
		key := msg.String()
		if m.pending != nil {
			switch key {
			case "y", "Y", "enter":
				_ = m.broker.Resolve(*m.pending, true)
				m.addLog("Approved: " + m.pending.Call.Name)
				m.advanceApprovalQueue()
				return m, nil
			case "n", "N", "esc":
				_ = m.broker.Resolve(*m.pending, false)
				m.addLog("Rejected: " + m.pending.Call.Name)
				m.advanceApprovalQueue()
				return m, nil
			case "e", "E", "tab":
				m.showDetails = !m.showDetails
				return m, nil
			}
			return m, nil
		}
		switch key {
		case "ctrl+c":
			if m.cancelTurn != nil {
				m.cancelTurn()
				m.cancelTurn = nil
				return m, nil
			}
			return m, tea.Quit
		case "esc":
			if m.cancelTurn != nil {
				m.cancelTurn()
				m.addLog(mutedStyle.Render("Interrupt requested…"))
				return m, nil
			}
		case "ctrl+s":
			text := strings.TrimSpace(m.input.Value())
			if text == "" || m.busy {
				return m, nil
			}
			m.input.Reset()
			if strings.HasPrefix(text, "/") {
				return m, m.handleCommand(text)
			}
			return m, m.submit(text)
		case "ctrl+l":
			m.log = nil
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) View() tea.View {
	var b strings.Builder
	b.WriteString(titleStyle.Render("CODER"))
	b.WriteString(mutedStyle.Render("  ·  " + m.provider + " / " + m.modelName))
	b.WriteString("\n")
	visible := m.log
	maxLines := m.height - 11
	if maxLines < 8 {
		maxLines = 8
	}
	if len(visible) > maxLines {
		visible = visible[len(visible)-maxLines:]
	}
	for _, line := range visible {
		b.WriteString(line)
		b.WriteString("\n")
	}
	if m.streaming.Len() > 0 {
		b.WriteString(assistantStyle.Render("Coder: "))
		b.WriteString(m.streaming.String())
		b.WriteString("\n")
	}
	if m.busy {
		b.WriteString(mutedStyle.Render("Thinking / working…"))
		b.WriteString("\n")
	}
	if m.pending != nil {
		b.WriteString("\n")
		b.WriteString(warningStyle.Render("┌─ APPROVAL REQUIRED ─────────────────────────────────"))
		b.WriteString("\n")
		b.WriteString(warningStyle.Render("│ ") + "Tool: " + m.pending.Call.Name + "\n")
		if m.showDetails {
			input, _ := json.MarshalIndent(m.pending.Call.Input, "│ ", "  ")
			b.WriteString("│ " + string(input) + "\n")
		} else {
			b.WriteString(mutedStyle.Render("│ Press E to inspect arguments") + "\n")
		}
		b.WriteString(warningStyle.Render("└─────────────────────────────────────────────────────"))
		b.WriteString("\n")
		b.WriteString("[Y] Approve once   [N] Reject   [E] Inspect arguments")
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(borderStyle.Width(max(20, m.width-4)).Render(m.input.View()))
	b.WriteString("\n")
	status := fmt.Sprintf("%s  ·  session %s  ·  Ctrl+S send  ·  /help", m.workspace, shortID(m.sessionID))
	b.WriteString(mutedStyle.Render(status))
	v := tea.NewView(b.String())
	return v
}

func (m *Model) submit(prompt string) tea.Cmd {
	m.busy = true
	m.started = time.Now()
	m.streaming.Reset()
	m.addLog(userStyle.Render("You: ") + prompt)
	_ = m.sessions.Append(m.sessionID, session.Record{Type: "user", Content: prompt})
	if m.planning && likelyComplex(prompt) {
		prompt = "First inspect the relevant project context and briefly present an implementation plan. Do not modify files until the user approves each required operation.\n\nUser request: " + prompt
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.turnCtx, m.cancelTurn = ctx, cancel
	return func() tea.Msg {
		stream, err := m.engine.RunStream(ctx, prompt, m.history())
		return streamReadyMsg{stream: stream, err: err}
	}
}

func (m *Model) history() []agentic.Message {
	if len(m.historyCache) > 0 {
		return m.historyCache
	}
	data, err := m.sessions.LoadHistory(m.sessionID)
	if err != nil || len(data) == 0 {
		return nil
	}
	history, err := agentic.LoadHistory(data)
	if err != nil {
		m.addLog(warningStyle.Render("Could not restore conversation history: ") + err.Error())
		return nil
	}
	return history.Messages
}

func (m *Model) handleStreamEvent(event agentic.StreamEvent) {
	switch event.Type {
	case agentic.StreamEventTextDelta:
		m.streaming.WriteString(event.Delta)
	case agentic.StreamEventToolCallStart:
		if m.verbose && event.ToolUse != nil {
			m.addLog(mutedStyle.Render("↳ tool call: ") + event.ToolUse.Name)
		}
	case agentic.StreamEventToolCallDelta:
		// Keep streamed argument fragments out of the main transcript; the approval pane shows the parsed input.
	case agentic.StreamEventToolResult:
		if strings.TrimSpace(event.Delta) != "" {
			result := strings.TrimSpace(event.Delta)
			if m.compactToolActivity && len(result) > 2000 {
				result = result[:2000] + "… [truncated in the activity view]"
			}
			m.addLog(mutedStyle.Render("↳ result: ") + result)
		} else if m.verbose {
			m.addLog(mutedStyle.Render("↳ tool result received"))
		}
	case agentic.StreamEventThinkingDelta:
		// Reasoning content is intentionally not rendered by default.
	case agentic.StreamEventError:
		if event.Error != nil {
			m.addLog(warningStyle.Render("Agent error: ") + event.Error.Error())
		}
	case agentic.StreamEventDone:
		// The final message is stored from the execution snapshot when the channel closes.
	}
}

func (m *Model) finishTurn() tea.Cmd {
	if m.stream != nil {
		if snapshot, ok := m.stream.Snapshot(); ok {
			m.historyCache = snapshot.Messages
			data, err := agentic.NewHistory(snapshot.Messages...).SaveJSON()
			if err == nil {
				err = m.sessions.SaveHistory(m.sessionID, data)
			}
			if err != nil {
				m.addLog(warningStyle.Render("Session persistence error: ") + err.Error())
			}
		}
	}
	if m.streaming.Len() > 0 {
		m.addLog(assistantStyle.Render("Coder: ") + m.streaming.String())
		m.streaming.Reset()
	}
	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}
	m.stream, m.turnCtx = nil, nil
	m.busy = false
	if !m.started.IsZero() {
		m.addLog(mutedStyle.Render(fmt.Sprintf("Completed in %s", time.Since(m.started).Round(time.Millisecond))))
		m.started = time.Time{}
	}
	return nil
}

func (m *Model) addLog(line string) {
	m.log = append(m.log, line)
	if len(m.log) > 500 {
		m.log = append([]string(nil), m.log[len(m.log)-500:]...)
	}
}

func (m *Model) activateApproval(request approval.Request) {
	m.pending = &request
	m.showDetails = false
	m.addLog(warningStyle.Render("Approval required: ") + request.Call.Name)
}

func (m *Model) advanceApprovalQueue() {
	m.pending = nil
	if len(m.approvalQueue) == 0 {
		return
	}
	next := m.approvalQueue[0]
	m.approvalQueue = m.approvalQueue[1:]
	m.activateApproval(next)
}

func waitApproval(broker *approval.Broker) tea.Cmd {
	return func() tea.Msg {
		req := <-broker.Requests()
		return approvalMsg{request: req}
	}
}

func waitStream(events <-chan agentic.StreamEvent) tea.Cmd {
	return func() tea.Msg {
		event, ok := <-events
		return streamEventMsg{event: event, ok: ok}
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func likelyComplex(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, term := range []string{"refactor", "implement", "migrate", "architecture", "multiple", "redesign", "integrate", "debug", "fix bug", "feature"} {
		if strings.Contains(p, term) {
			return true
		}
	}
	return len(strings.Fields(prompt)) > 35
}
