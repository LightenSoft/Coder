package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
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
	Activity            *activityevents.Broker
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
	engine         ChatEngine
	broker         *approval.Broker
	activityBroker *activityevents.Broker
	sessions       *session.Store
	sessionID      string
	workspace      string
	provider       string
	modelName      string
	configPath     string
	available      []string
	switchModel    Switcher

	input               textarea.Model
	conversation        viewport.Model
	activityViewport    viewport.Model
	activities          []ToolActivity
	activityOpen        bool
	activityCursor      int
	activityExpanded    map[string]bool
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
	turnFailed          bool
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
	approvalMsg struct {
		request approval.Request
	}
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
		engine: opts.Engine, broker: opts.Broker, activityBroker: opts.Activity, sessions: opts.Sessions,
		sessionID: opts.SessionID, workspace: opts.Workspace,
		provider: opts.Provider, modelName: opts.Model, configPath: opts.ConfigPath,
		available: opts.Available, switchModel: opts.SwitchModel, input: input,
		conversation:     viewport.New(viewport.WithWidth(80), viewport.WithHeight(12)),
		activityViewport: viewport.New(viewport.WithWidth(80), viewport.WithHeight(1)),
		activityExpanded: make(map[string]bool), activityCursor: -1,
		planning: opts.Planning, verbose: opts.Verbose,
		compactToolActivity: opts.CompactToolActivity,
	}

	m.conversation.SoftWrap = true
	m.conversation.FillHeight = true
	m.conversation.MouseWheelEnabled = true
	m.activityViewport.SoftWrap = true
	m.activityViewport.MouseWheelEnabled = true

	m.addLog(titleStyle.Render("Coder") + "  " + mutedStyle.Render("local-first engineering agent"))
	m.addLog(mutedStyle.Render("Workspace: " + opts.Workspace))
	m.addLog(mutedStyle.Render("Model: " + opts.Provider + " / " + opts.Model))
	m.addLog(mutedStyle.Render("Approval: per operation · Shell and file mutations require approval"))
	m.addLog(mutedStyle.Render("Enter adds a line · Ctrl+S sends · Esc interrupts · /help lists commands"))

	return m
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(waitApproval(m.broker), waitActivity(m.activityBroker))
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
		m.input.SetWidth(max(1, m.width-4))
		m.resizeConversation()
		return m, nil

	case approvalMsg:
		if m.pending == nil {
			m.activateApproval(msg.request)
		} else {
			m.approvalQueue = append(m.approvalQueue, msg.request)
		}
		return m, waitApproval(m.broker)

	case activityEventMsg:
		m.handleActivityEvent(msg.event)
		return m, waitActivity(m.activityBroker)

	case streamReadyMsg:
		if msg.err != nil {
			m.turnFailed = true
			m.addLog(warningStyle.Render("Agent error: ") + msg.err.Error())
			return m, m.finishTurn()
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

		if m.handleActivityKey(key) {
			return m, nil
		}

		if m.pending != nil {
			switch key {
			case "pgup", "ctrl+u":
				m.conversation.PageUp()
				return m, nil
			case "pgdown", "ctrl+d":
				m.conversation.PageDown()
				return m, nil
			case "ctrl+home":
				m.conversation.GotoTop()
				return m, nil
			case "ctrl+end":
				m.conversation.GotoBottom()
				return m, nil
			case "y", "Y", "enter":
				_ = m.broker.Resolve(*m.pending, true)
				// The handler publishes Running once execution actually begins.
				m.advanceApprovalQueue()
				return m, nil
			case "n", "N", "esc":
				_ = m.broker.Resolve(*m.pending, false)
				m.markToolRejected(m.pending.Call)
				m.advanceApprovalQueue()
				return m, nil
			case "e", "E", "tab":
				m.showDetails = !m.showDetails
				m.resizeConversation()
				return m, nil
			}
			return m, nil
		}

		switch key {
		case "pgup", "ctrl+u":
			m.conversation.PageUp()
			return m, nil
		case "pgdown", "ctrl+d":
			m.conversation.PageDown()
			return m, nil
		case "ctrl+home":
			m.conversation.GotoTop()
			return m, nil
		case "ctrl+end":
			m.conversation.GotoBottom()
			return m, nil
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
			m.refreshConversation()
			return m, nil
		}
	}

	var inputCmd, viewportCmd tea.Cmd
	if _, isKey := msg.(tea.KeyPressMsg); !isKey {
		if m.activityOpen {
			m.activityViewport, viewportCmd = m.activityViewport.Update(msg)
		} else {
			m.conversation, viewportCmd = m.conversation.Update(msg)
		}
	}

	m.input, inputCmd = m.input.Update(msg)
	m.resizeConversation()

	return m, tea.Batch(inputCmd, viewportCmd)
}

func (m *Model) View() tea.View {
	parts := []string{m.headerView(), m.conversation.View()}

	if approval := m.approvalView(); approval != "" {
		parts = append(parts, approval)
	}

	parts = append(parts, m.composerView(), m.statusView(), m.activityView())

	v := tea.NewView(strings.Join(parts, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "Coder"

	return v
}

func (m *Model) headerView() string {
	content := titleStyle.Render("CODER") + mutedStyle.Render("  ·  "+m.provider+" / "+m.modelName)
	return lipgloss.NewStyle().Width(max(1, m.width)).Render(content)
}

func (m *Model) composerView() string {
	return borderStyle.Width(max(1, m.width-4)).Render(m.input.View())
}

func (m *Model) statusView() string {
	workspace := filepath.Base(m.workspace)
	if workspace == "." || workspace == string(filepath.Separator) {
		workspace = m.workspace
	}

	statusText := fmt.Sprintf("%s  ·  session %s  ·  PgUp/PgDn scroll  ·  Ctrl+T activity  ·  Ctrl+S send  ·  /help",
		workspace, shortID(m.sessionID))

	if m.activityOpen {
		statusText += "  ·  Ctrl+O details  ·  Ctrl+J/K select  ·  Alt+PgUp/PgDn activity scroll"
	}

	if m.conversation.TotalLineCount() > m.conversation.Height() {
		statusText += fmt.Sprintf("  ·  %.0f%%", m.conversation.ScrollPercent()*100)
	}

	return lipgloss.NewStyle().Width(max(1, m.width)).Render(mutedStyle.Render(statusText))
}

func (m *Model) approvalView() string {
	if m.pending == nil {
		return ""
	}

	var b strings.Builder
	b.WriteString(warningStyle.Render("┌─ APPROVAL REQUIRED ─"))
	b.WriteString("\n")
	b.WriteString(warningStyle.Render("│ ") + "Tool: " + m.pending.Call.Name + "\n")

	if m.showDetails {
		input, _ := json.MarshalIndent(m.pending.Call.Input, "│ ", "  ")
		b.WriteString("│ " + string(input) + "\n")
	} else {
		b.WriteString(mutedStyle.Render("│ Press E to inspect arguments") + "\n")
	}

	b.WriteString(warningStyle.Render("└─────────────────────") + "\n")
	b.WriteString("[Y] Approve once   [N] Reject   [E] Inspect arguments")

	return b.String()
}

// resizeConversation reserves terminal rows for the header, approval details,
// composer, status line, and Activity panel. The viewport receives every
// remaining row.
func (m *Model) resizeConversation() {
	if m.width <= 0 || m.height <= 0 {
		return
	}

	wasAtBottom := m.conversation.AtBottom()
	m.input.SetWidth(max(1, m.width-4))
	m.updateActivityViewportHeight()

	reserved := lipgloss.Height(m.headerView()) +
		lipgloss.Height(m.composerView()) +
		lipgloss.Height(m.statusView()) +
		lipgloss.Height(m.activityView())

	if approval := m.approvalView(); approval != "" {
		reserved += lipgloss.Height(approval)
	}

	m.conversation.SetWidth(max(1, m.width))
	m.conversation.SetHeight(max(1, m.height-reserved))
	m.syncConversation(wasAtBottom)
}

func (m *Model) conversationContent() string {
	content := strings.Join(m.log, "\n")

	if m.streaming.Len() > 0 {
		if content != "" {
			content += "\n"
		}
		content += assistantStyle.Render("Coder: ") + m.streaming.String()
	} else if m.busy {
		if content != "" {
			content += "\n"
		}
		content += mutedStyle.Render("Thinking / working…")
	}

	return content
}

func (m *Model) syncConversation(followOutput bool) {
	m.conversation.SetContent(m.conversationContent())

	if followOutput || m.conversation.TotalLineCount() <= m.conversation.Height() {
		m.conversation.GotoBottom()
	}
}

func (m *Model) refreshConversation() {
	m.syncConversation(m.conversation.AtBottom())
}

func (m *Model) submit(prompt string) tea.Cmd {
	m.resetActivity()
	m.busy = true
	m.started = time.Now()
	m.streaming.Reset()
	m.appendUserTranscript(prompt)

	if m.sessions != nil {
		if err := m.sessions.Append(m.sessionID, session.Record{Type: "user", Content: prompt}); err != nil {
			m.addLog(warningStyle.Render("Transcript persistence error: ") + err.Error())
		}
	}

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
		followOutput := m.conversation.AtBottom()
		m.streaming.WriteString(event.Delta)
		m.syncConversation(followOutput)

	case agentic.StreamEventToolCallStart:
		m.addToolPreview(event.ToolUse)

	case agentic.StreamEventToolCallDelta:
		// Keep streamed argument fragments out of the main transcript; the
		// approval pane shows the parsed input.

	case agentic.StreamEventToolResult:
		// Tool results are delivered to the Activity panel through the tool
		// lifecycle broker. They intentionally never enter the chat transcript.

	case agentic.StreamEventThinkingDelta:
		// Reasoning content is intentionally not rendered by default.

	case agentic.StreamEventError:
		m.turnFailed = true
		if event.Error != nil {
			m.addLog(warningStyle.Render("Agent error: ") + event.Error.Error())
		} else {
			m.addLog(warningStyle.Render("Agent error: provider stream failed without an error detail"))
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

			if err == nil && m.sessions != nil {
				err = m.sessions.SaveHistory(m.sessionID, data)
			}

			if err != nil {
				m.addLog(warningStyle.Render("Session persistence error: ") + err.Error())
			}
		}
	}

	if response := strings.TrimSpace(m.streaming.String()); response != "" {
		status := "complete"
		if m.turnFailed {
			status = "partial"
		}

		if m.sessions != nil {
			if err := m.sessions.Append(m.sessionID, session.Record{
				Type:    "assistant",
				Content: response,
				Status:  status,
			}); err != nil {
				m.addLog(warningStyle.Render("Transcript persistence error: ") + err.Error())
			}
		}

		m.appendAssistantTranscript(response, m.turnFailed)
	}

	m.streaming.Reset()

	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}

	m.stream, m.turnCtx = nil, nil
	m.busy = false
	m.refreshConversation()

	if !m.started.IsZero() {
		elapsed := time.Since(m.started).Round(time.Millisecond)
		if m.turnFailed {
			m.addLog(warningStyle.Render(fmt.Sprintf("Failed in %s", elapsed)))
		} else {
			m.addLog(mutedStyle.Render(fmt.Sprintf("Completed in %s", elapsed)))
		}
		m.started = time.Time{}
	}

	m.turnFailed = false
	return nil
}

func (m *Model) addLog(line string) {
	followOutput := m.conversation.AtBottom()
	m.log = append(m.log, line)
	m.syncConversation(followOutput)
}

func (m *Model) activateApproval(request approval.Request) {
	m.pending = &request
	m.showDetails = false
	m.markToolAwaitingApproval(request.Call)
	m.resizeConversation()
}

func (m *Model) advanceApprovalQueue() {
	m.pending = nil

	if len(m.approvalQueue) == 0 {
		m.resizeConversation()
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

	for _, term := range []string{
		"refactor", "implement", "migrate", "architecture", "multiple",
		"redesign", "integrate", "debug", "fix bug", "feature",
	} {
		if strings.Contains(p, term) {
			return true
		}
	}

	return len(strings.Fields(prompt)) > 35
}
