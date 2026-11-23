package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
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
	"github.com/ubpat16/coder/internal/notify"
	"github.com/ubpat16/coder/internal/session"
)

type ChatEngine interface {
	RunStream(context.Context, string, string, []agentic.Message) (*agentic.StreamResult, []string, error)
}

type SessionRecoverer interface {
	RecoverSession(context.Context, string, []agentic.Message) ([]agentic.Message, []string, error)
}

type SessionCloser interface {
	CloseSession(context.Context, string) error
}

type Switcher func(provider, modelID string) (ChatEngine, error)

type Options struct {
	AppContext           context.Context
	Engine               ChatEngine
	Broker               *approval.Broker
	Activity             *activityevents.Broker
	PlanEvents           <-chan session.PlanEvent
	Sessions             *session.Store
	SessionID            string
	ResumeAvailable      bool
	Workspace            string
	Provider             string
	Model                string
	ConfigPath           string
	Available            []string
	SwitchModel          Switcher
	Planning             bool
	Verbose              bool
	CompactToolActivity  bool
	NotificationsEnabled bool
	Notify               func(context.Context, string, string) error
	Theme                string
}

type Model struct {
	appContext         context.Context
	engine             ChatEngine
	broker             *approval.Broker
	activityBroker     *activityevents.Broker
	planEvents         <-chan session.PlanEvent
	plan               *session.Plan
	planOpen           bool
	planFocus          bool
	planCursor         int
	planSelectedTaskID string
	planCursorTouched  bool
	planDetails        bool
	planClockRunning   bool
	planViewport       viewport.Model
	sessions           *session.Store
	sessionID          string
	workspace          string
	provider           string
	modelName          string
	configPath         string
	available          []string
	switchModel        Switcher

	input                textarea.Model
	conversation         viewport.Model
	activityViewport     viewport.Model
	activities           []ToolActivity
	activityOpen         bool
	activityCursor       int
	activityExpanded     map[string]bool
	width                int
	height               int
	log                  []string
	streaming            strings.Builder
	thinking             strings.Builder
	stream               *agentic.StreamResult
	turnCtx              context.Context
	cancelTurn           context.CancelFunc
	pending              *approval.Request
	approvalQueue        []approval.Request
	showDetails          bool
	showHelp             bool
	busy                 bool
	recovering           bool
	planning             bool
	verbose              bool
	compactToolActivity  bool
	notificationsEnabled bool
	notifier             func(context.Context, string, string) error
	started              time.Time
	turnFailed           bool
	turnCancelled        bool
	historyCache         []agentic.Message
	theme                theme
}

type streamReadyMsg struct {
	stream        *agentic.StreamResult
	indeterminate []string
	err           error
}

type streamEventMsg struct {
	event agentic.StreamEvent
	ok    bool
}

type planEventMsg struct {
	event session.PlanEvent
	ok    bool
}

type planClockTickMsg struct{}

type (
	notificationDoneMsg struct{}
	approvalMsg         struct {
		request approval.Request
	}
	switchResultMsg struct {
		engine          ChatEngine
		provider, model string
		err             error
	}
	sessionRecoveredMsg struct {
		sessionID     string
		messages      []agentic.Message
		indeterminate []string
		err           error
		continueTask  bool
	}
)

func New(opts Options) *Model {
	appContext := opts.AppContext
	if appContext == nil {
		appContext = context.Background()
	}

	input := textarea.New()
	input.Prompt = "› "
	input.Placeholder = "Ask Coder to inspect, debug, or change your project…"
	input.ShowLineNumbers = false
	input.MinHeight = 1
	input.MaxHeight = 6
	input.DynamicHeight = true
	input.Focus()

	sender := opts.Notify
	if sender == nil {
		sender = notify.Send
	}
	uiTheme, err := newTheme(opts.Theme)
	if err != nil {
		uiTheme, _ = newTheme(ThemeAuto)
	}

	m := &Model{
		appContext: appContext,
		engine:     opts.Engine, broker: opts.Broker, activityBroker: opts.Activity, sessions: opts.Sessions,
		sessionID: opts.SessionID, workspace: opts.Workspace,
		provider: opts.Provider, modelName: opts.Model, configPath: opts.ConfigPath,
		available: opts.Available, switchModel: opts.SwitchModel, input: input,
		conversation:     viewport.New(viewport.WithWidth(80), viewport.WithHeight(12)),
		activityViewport: viewport.New(viewport.WithWidth(80), viewport.WithHeight(1)),
		planViewport:     viewport.New(viewport.WithWidth(36), viewport.WithHeight(12)),
		planEvents:       opts.PlanEvents,
		activityExpanded: make(map[string]bool), activityCursor: -1,
		planning: opts.Planning, verbose: opts.Verbose,
		compactToolActivity:  opts.CompactToolActivity,
		notificationsEnabled: opts.NotificationsEnabled, notifier: sender,
		theme: uiTheme,
	}

	m.conversation.SoftWrap = true
	m.planViewport.SoftWrap = true
	m.planViewport.MouseWheelEnabled = true
	m.conversation.FillHeight = true
	m.conversation.MouseWheelEnabled = true
	m.activityViewport.SoftWrap = true
	m.activityViewport.MouseWheelEnabled = true

	m.reloadPlanFromStore()
	m.addLog(m.theme.muted.Render("Workspace: " + opts.Workspace))
	m.addLog(m.theme.muted.Render("Model: " + opts.Provider + " / " + opts.Model))
	if opts.ResumeAvailable {
		m.addLog(m.theme.muted.Render("An existing workspace session is available. Use /continue to recover its latest durable checkpoint and continue the previous task, or /new to start fresh."))
	}

	return m
}

func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{waitApproval(m.broker), waitActivity(m.activityBroker), waitPlanEvent(m.planEvents)}
	if planClock := m.ensurePlanClock(); planClock != nil {
		cmds = append(cmds, planClock)
	}
	if m.theme.auto {
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, msg.Width), max(1, msg.Height)
		m.input.SetWidth(max(1, m.width-4))
		m.resizeConversation()
		return m, nil
	case tea.BackgroundColorMsg:
		if !m.theme.auto {
			return m, nil
		}
		if msg.IsDark() {
			m.theme = makeTheme(ThemeDark)
		} else {
			m.theme = makeTheme(ThemeLight)
		}
		m.theme.auto = true
		m.refreshConversation()
		m.resizeConversation()
		return m, nil

	case approvalMsg:
		if m.pending == nil {
			m.activateApproval(msg.request)
		} else {
			m.approvalQueue = append(m.approvalQueue, msg.request)
		}
		m.refreshPlanViewport()
		cmds := []tea.Cmd{waitApproval(m.broker)}
		if notification := m.approvalNotification(msg.request); notification != nil {
			cmds = append(cmds, notification)
		}
		return m, tea.Batch(cmds...)

	case notificationDoneMsg:
		return m, nil

	case activityEventMsg:
		m.handleActivityEvent(msg.event)
		if m.plan != nil && m.planOpen {
			m.refreshPlanViewport()
		}
		return m, waitActivity(m.activityBroker)

	case planEventMsg:
		if msg.ok && msg.event.SessionID == m.sessionID {
			m.reloadPlanFromStore()
			m.resizeConversation()
		}
		cmds := make([]tea.Cmd, 0, 2)
		if msg.ok {
			cmds = append(cmds, waitPlanEvent(m.planEvents))
		}
		if planClock := m.ensurePlanClock(); planClock != nil {
			cmds = append(cmds, planClock)
		}
		return m, tea.Batch(cmds...)

	case planClockTickMsg:
		if m.plan == nil || !m.planOpen || !m.busy {
			m.planClockRunning = false
			return m, nil
		}
		m.refreshPlanViewport()
		return m, planClockTick()

	case streamReadyMsg:
		if len(msg.indeterminate) > 0 {
			m.addLog(m.theme.warning.Render("Recovered without re-running tools whose outcome was unknown: ") + strings.Join(msg.indeterminate, ", ") + ". Inspect their effects before relying on the result.")
		}
		if msg.err != nil {
			m.turnFailed = true
			m.reportAgentError("stream initialization", msg.err)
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
			m.addLog(m.theme.warning.Render("Model switch failed: ") + msg.err.Error())
			return m, nil
		}
		if closer, ok := m.engine.(SessionCloser); ok {
			if err := closer.CloseSession(m.appContext, m.sessionID); err != nil {
				m.addLog(m.theme.warning.Render("Model switch could not release the active session: ") + err.Error())
				return m, nil
			}
		}
		m.engine, m.provider, m.modelName = msg.engine, msg.provider, msg.model
		m.addLog("Active model changed to " + msg.provider + " / " + msg.model)
		_ = m.sessions.Append(m.sessionID, session.Record{Type: "model", Model: msg.provider + "/" + msg.model})
		return m, nil

	case sessionRecoveredMsg:
		if msg.sessionID != m.sessionID {
			return m, nil
		}
		m.recovering = false
		m.refreshPlanViewport()
		if msg.err != nil {
			m.addLog(m.theme.warning.Render("Checkpoint recovery failed: ") + msg.err.Error())
			m.refreshConversation()
			return m, nil
		}
		m.applyRecoveredHistory(msg.messages)
		if len(msg.indeterminate) > 0 {
			m.addLog(m.theme.warning.Render("Recovery continued without re-running tools whose outcome was unknown: ") + strings.Join(msg.indeterminate, ", ") + ". Inspect their effects before relying on the result.")
		} else {
			m.addLog(m.theme.muted.Render("Session checkpoint recovered."))
		}
		m.refreshConversation()
		if msg.continueTask {
			return m, m.submit(m.continuationPrompt())
		}
		return m, nil

	case tea.KeyPressMsg:
		key := msg.String()
		if key == "f1" {
			m.showHelp = !m.showHelp
			m.resizeConversation()
			return m, nil
		}

		if m.handlePlanKey(key) {
			return m, m.ensurePlanClock()
		}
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
				m.turnCancelled = true
				m.cancelTurn()
				m.cancelTurn = nil
				return m, nil
			}
			return m, tea.Quit
		case "esc":
			if m.cancelTurn != nil {
				m.turnCancelled = true
				m.cancelTurn()
				m.addLog(m.theme.muted.Render("Interrupt requested…"))
				return m, nil
			}
		case "ctrl+s":
			text := strings.TrimSpace(m.input.Value())
			if text == "" || m.busy || m.recovering {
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
		if m.planFocus && m.plan != nil {
			m.planViewport, viewportCmd = m.planViewport.Update(msg)
		} else if m.activityOpen {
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
	parts := []string{m.headerView()}

	if m.plan != nil && m.planOpen && m.planNarrowMode() && m.planFocus {
		parts = append(parts, m.planViewport.View())
	} else if m.planVisibleInSplit() {
		separatorLines := strings.TrimSuffix(strings.Repeat("│\n", m.conversation.Height()), "\n")
		separator := lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Render(separatorLines)
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.conversation.View(), separator, m.planViewport.View()))
	} else {
		if m.plan != nil && m.planOpen && m.planNarrowMode() {
			parts = append(parts, m.planSummaryView())
		}
		parts = append(parts, m.conversation.View())
	}

	if approval := m.approvalView(); approval != "" {
		parts = append(parts, approval)
	}
	if help := m.helpView(); help != "" {
		parts = append(parts, help)
	}

	parts = append(parts, m.composerView(), m.statusView(), m.activityView())

	v := tea.NewView(strings.Join(parts, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "Coder"

	return v
}

func (m *Model) headerView() string {
	content := m.theme.title.Render("CODER") + m.theme.muted.Render("  "+m.workspaceLabel()+"  ·  "+m.provider+" / "+m.modelName)
	return lipgloss.NewStyle().Width(max(1, m.width)).Render(content)
}

func (m *Model) composerView() string {
	return m.theme.border.Width(max(1, m.width-4)).Render(m.input.View())
}

func (m *Model) statusView() string {
	statusText := fmt.Sprintf("session %s  ·  Ctrl+S send  ·  Ctrl+T activity  ·  F1 help", shortID(m.sessionID))
	if m.plan != nil {
		switch {
		case m.planFocus:
			statusText += "  ·  ↑/↓ tasks  ·  Enter details  ·  Esc return"
		case m.planNarrowMode():
			statusText += "  ·  Ctrl+P view plan"
		case m.planOpen:
			statusText += "  ·  Ctrl+P hide plan  ·  Tab focus plan"
		default:
			statusText += "  ·  Ctrl+P show plan"
		}
	}
	if m.recovering {
		statusText = "recovering checkpoint…  ·  " + statusText
	}

	if m.activityOpen {
		statusText += "  ·  Ctrl+O details  ·  Ctrl+J/K select"
	}

	if m.conversation.TotalLineCount() > m.conversation.Height() {
		statusText += fmt.Sprintf("  ·  %.0f%%", m.conversation.ScrollPercent()*100)
	}

	return lipgloss.NewStyle().Width(max(1, m.width)).Render(m.theme.muted.Render(statusText))
}

func (m *Model) helpView() string {
	if !m.showHelp {
		return ""
	}
	content := m.theme.assistant.Render("Keyboard shortcuts") + "\n" +
		"Ctrl+S send  ·  Enter newline  ·  Esc stop/reject  ·  Ctrl+T activity  ·  Ctrl+P plan\n" +
		m.theme.muted.Render("PgUp/PgDn conversation  ·  Tab focus plan  ·  F1 close help  ·  /help commands")
	return m.theme.border.Width(max(1, m.width-4)).Render(content)
}

func (m *Model) workspaceLabel() string {
	workspace := filepath.Base(m.workspace)
	if workspace == "." || workspace == string(filepath.Separator) {
		return m.workspace
	}
	return workspace
}

func operationLabel(name string) string {
	labels := map[string]string{
		"run_command": "Run command",
		"ssh_exec":    "Run remote command",
		"write_file":  "Write file",
		"edit_file":   "Edit file",
		"apply_patch": "Apply patch",
	}
	if label, ok := labels[name]; ok {
		return label
	}
	return name
}

func (m *Model) approvalView() string {
	if m.pending == nil {
		return ""
	}

	var b strings.Builder
	b.WriteString(m.theme.warning.Render("Approval required") + "  " + operationLabel(m.pending.Call.Name) + "\n")
	b.WriteString(m.theme.muted.Render("Review this operation before it can access your workspace.") + "\n")

	if m.showDetails {
		input, _ := json.MarshalIndent(m.pending.Call.Input, "│ ", "  ")
		b.WriteString(string(input) + "\n")
	} else {
		b.WriteString(m.theme.muted.Render("Press E to inspect arguments") + "\n")
	}
	b.WriteString(m.theme.warning.Render("[Y] Approve once") + "   " + m.theme.muted.Render("[N] Reject   [E] Details"))
	return m.theme.approval.Width(max(1, m.width-4)).Render(b.String())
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

	if m.plan != nil && m.planOpen && m.planNarrowMode() && !m.planFocus {
		reserved += lipgloss.Height(m.planSummaryView())
	}
	if approval := m.approvalView(); approval != "" {
		reserved += lipgloss.Height(approval)
	}
	if help := m.helpView(); help != "" {
		reserved += lipgloss.Height(help)
	}

	// View joins its visible sections with newline separators. Reserve those
	// rows too, otherwise the last section can spill below the terminal.
	separators := 4 // header, main viewport, composer, status, activity
	if m.plan != nil && m.planOpen && m.planNarrowMode() && !m.planFocus {
		separators++ // compact plan summary is an additional section
	}
	if m.approvalView() != "" {
		separators++
	}
	if m.helpView() != "" {
		separators++
	}

	conversationHeight := max(1, m.height-reserved-separators)
	if m.planVisibleInSplit() {
		planWidth := m.planPanelWidth()
		chatWidth := max(24, m.width-planWidth-1)
		m.conversation.SetWidth(chatWidth)
		m.planViewport.SetWidth(max(1, planWidth))
		m.planViewport.SetHeight(conversationHeight)
	} else {
		m.conversation.SetWidth(max(1, m.width))
		if m.plan != nil && m.planOpen && m.planFocus {
			m.planViewport.SetWidth(max(1, m.width-2))
			m.planViewport.SetHeight(conversationHeight)
		} else {
			m.planViewport.SetWidth(max(1, m.width))
			m.planViewport.SetHeight(conversationHeight)
		}
	}
	m.conversation.SetHeight(conversationHeight)
	m.refreshPlanViewport()
	m.syncConversation(wasAtBottom)
}

func (m *Model) conversationContent() string {
	parts := make([]string, 0, len(m.log)+3)
	if len(m.log) > 0 {
		parts = append(parts, strings.Join(m.log, "\n"))
	}

	if thinking := strings.TrimSpace(m.thinking.String()); thinking != "" {
		parts = append(parts, m.theme.muted.Render("Coder · thinking")+"\n"+m.theme.thinking.Render(thinking))
	}

	if streaming := strings.TrimSpace(m.streaming.String()); streaming != "" {
		parts = append(parts, m.theme.muted.Render("Coder · working")+"\n"+m.theme.progress.Render(streaming))
	} else if m.busy && m.thinking.Len() == 0 {
		parts = append(parts, m.theme.progress.Render("Working…"))
	}

	return strings.Join(parts, "\n\n")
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
	if m.busy || m.recovering {
		m.addLog("Cannot submit another prompt while a turn or checkpoint recovery is active.")
		return nil
	}
	m.resetActivity()
	m.stream = nil
	m.turnFailed = false
	m.turnCancelled = false
	m.busy = true
	m.started = time.Now()
	m.streaming.Reset()
	m.thinking.Reset()
	m.appendUserTranscript(prompt)

	if m.sessions != nil {
		if err := m.sessions.Append(m.sessionID, session.Record{Type: "user", Content: prompt}); err != nil {
			m.addLog(m.theme.warning.Render("Transcript persistence error: ") + err.Error())
		}
	}

	if m.planning && likelyComplex(prompt) {
		prompt = "First inspect the relevant project context and call plan_get. If no active plan exists, present a concise implementation plan and persist it with plan_create before implementation. If a plan already exists, continue or update that plan rather than creating a duplicate. Do not modify workspace files until the user approves each required operation.\n\nUser request: " + prompt
	}

	ctx, cancel := context.WithCancel(m.appContext)
	m.turnCtx, m.cancelTurn = ctx, cancel
	sessionID := m.sessionID
	history := m.history()

	run := func() tea.Msg {
		stream, indeterminate, err := m.engine.RunStream(ctx, sessionID, prompt, history)
		return streamReadyMsg{stream: stream, indeterminate: indeterminate, err: err}
	}
	m.refreshPlanViewport()
	if planClock := m.ensurePlanClock(); planClock != nil {
		return tea.Batch(run, planClock)
	}
	return run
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
		m.addLog(m.theme.warning.Render("Could not restore conversation history: ") + err.Error())
		return nil
	}

	return history.Messages
}

func (m *Model) handleStreamEvent(event agentic.StreamEvent) {
	switch event.Type {
	case agentic.StreamEventTextDelta:
		// Keep text and thinking segments in stream order. When text resumes
		// after a thinking block, commit the thinking block to the transient
		// display log before rendering the new text segment.
		m.flushThinking()
		followOutput := m.conversation.AtBottom()
		m.streaming.WriteString(event.Delta)
		m.syncConversation(followOutput)

	case agentic.StreamEventToolCallStart:
		// Text emitted immediately before a tool call is progress narration,
		// not the final answer. Keep it visible in this process only; the
		// persistent transcript is written exclusively by finishTurn.
		m.flushThinking()
		m.flushProgressNarration()
		m.addToolPreview(event.ToolUse)

	case agentic.StreamEventToolCallDelta:
		// Keep streamed argument fragments out of the main transcript; the
		// approval pane shows the parsed input.

	case agentic.StreamEventToolResult:
		// Tool results are delivered to the Activity panel through the tool
		// lifecycle broker. They intentionally never enter the chat transcript.

	case agentic.StreamEventThinkingDelta:
		// Thinking deltas are shown as transient UI content. Provider-specific
		// thinking blocks may remain in Agentic's protocol snapshot when needed
		// for signed/replayable provider context, but are never written to the
		// user-visible session transcript. Flush any preceding narration first
		// so the visible blocks retain the order emitted by the provider.
		m.flushProgressNarration()
		m.thinking.WriteString(event.Delta)
		m.syncConversation(m.conversation.AtBottom())

	case agentic.StreamEventError:
		m.turnFailed = true
		if event.Error != nil {
			m.reportAgentError("stream", event.Error)
		} else {
			m.reportAgentError("stream", fmt.Errorf("provider stream failed without an error detail"))
		}

	case agentic.StreamEventDone:
		// The final message is stored from the execution snapshot when the channel closes.
	}
}

func (m *Model) finishTurn() tea.Cmd {
	wasFailed := m.turnFailed
	wasCancelled := m.turnCancelled
	wasActive := !m.started.IsZero()
	// Thinking deltas are retained in the current UI session only. They are
	// intentionally not appended to the session transcript or restored later.
	m.flushThinking()

	// A failed or interrupted turn can contain incomplete assistant/tool
	// protocol messages. Keep the visible partial transcript and Activity
	// records, but never replace the last known-good LLM history snapshot.
	if messages, ok := m.successfulHistorySnapshot(); ok {
		m.historyCache = messages
		data, err := agentic.NewHistory(messages...).SaveJSON()

		if err == nil && m.sessions != nil {
			err = m.sessions.SaveHistory(m.sessionID, data)
		}

		if err != nil {
			m.addLog(m.theme.warning.Render("Session persistence error: ") + err.Error())
		}
	}

	if response := strings.TrimSpace(m.streaming.String()); response != "" {
		status := "complete"
		if wasFailed || wasCancelled {
			status = "partial"
		}

		if m.sessions != nil {
			if err := m.sessions.Append(m.sessionID, session.Record{
				Type:    "assistant",
				Content: response,
				Status:  status,
			}); err != nil {
				m.addLog(m.theme.warning.Render("Transcript persistence error: ") + err.Error())
			}
		}

		m.appendAssistantTranscript(response, wasFailed || wasCancelled)
	}

	m.streaming.Reset()
	m.thinking.Reset()

	if m.cancelTurn != nil {
		m.cancelTurn()
		m.cancelTurn = nil
	}

	m.stream, m.turnCtx = nil, nil
	m.busy = false
	m.refreshPlanViewport()
	m.refreshConversation()

	if !m.started.IsZero() {
		elapsed := time.Since(m.started).Round(time.Millisecond)
		if wasCancelled {
			m.addLog(m.theme.muted.Render(fmt.Sprintf("Stopped in %s", elapsed)))
		} else if wasFailed {
			m.addLog(m.theme.warning.Render(fmt.Sprintf("Failed in %s", elapsed)))
		} else {
			m.addLog(m.theme.muted.Render(fmt.Sprintf("Completed in %s", elapsed)))
		}
		m.started = time.Time{}
	}

	m.turnFailed = false
	m.turnCancelled = false
	if wasActive {
		return m.completionNotification(wasFailed, wasCancelled)
	}
	return nil
}

func (m *Model) flushProgressNarration() {
	narration := strings.TrimSpace(m.streaming.String())
	m.streaming.Reset()
	if narration == "" {
		return
	}
	m.appendEphemeralBlock("Coder · narration", narration, m.theme.progress)
}

func (m *Model) flushThinking() {
	thinking := strings.TrimSpace(m.thinking.String())
	m.thinking.Reset()
	if thinking == "" {
		return
	}
	m.appendEphemeralBlock("Coder · thinking", thinking, m.theme.thinking)
}

func (m *Model) appendEphemeralBlock(label, content string, style lipgloss.Style) {
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}

	rendered, err := m.renderMarkdown(content, m.width-6)
	if err != nil || strings.TrimSpace(rendered) == "" {
		rendered = content
	}
	rendered = strings.Trim(rendered, "\n")

	block := m.theme.muted.Render(label) + "\n" + style.Render(rendered)
	if len(m.log) > 0 && m.log[len(m.log)-1] != "" {
		m.log = append(m.log, "")
	}
	m.log = append(m.log, block)
	m.syncConversation(m.conversation.AtBottom())
}

func (m *Model) successfulHistorySnapshot() ([]agentic.Message, bool) {
	if m.turnFailed || m.turnCancelled || m.stream == nil {
		return nil, false
	}
	snapshot, ok := m.stream.Snapshot()
	if !ok {
		return nil, false
	}
	return sanitizeTransientAssistantContent(snapshot.Messages), true
}

// sanitizeTransientAssistantContent removes assistant narration from the
// current turn's persisted model transcript while retaining the final answer,
// tool-use protocol parts, and provider-managed thinking blocks. Provider
// thinking blocks may carry signatures required for valid replay; they are
// therefore kept in Agentic's private protocol history but never in the
// user-visible session transcript.
func sanitizeTransientAssistantContent(messages []agentic.Message) []agentic.Message {
	if len(messages) == 0 {
		return nil
	}

	lastUser := -1
	for i := range messages {
		if messages[i].Role == agentic.RoleUser {
			lastUser = i
		}
	}
	if lastUser < 0 {
		return append([]agentic.Message(nil), messages...)
	}

	lastAssistant := -1
	for i := lastUser + 1; i < len(messages); i++ {
		if messages[i].Role == agentic.RoleAssistant {
			lastAssistant = i
		}
	}

	filtered := make([]agentic.Message, 0, len(messages))
	for i, message := range messages {
		if i <= lastUser || message.Role != agentic.RoleAssistant {
			filtered = append(filtered, message)
			continue
		}

		// Only the last assistant message can be the final user-facing answer.
		// Text attached to tool calls and earlier assistant messages is progress
		// narration; keep their non-text protocol parts intact.
		keepText := i == lastAssistant && len(message.GetToolUses()) == 0
		parts := make([]agentic.Part, 0, len(message.Content))
		for _, part := range message.Content {
			if part.Type == agentic.ContentText && !keepText {
				continue
			}
			if part.Type == agentic.ContentThinking && !thinkingPartRequiresReplay(part) {
				continue
			}
			parts = append(parts, part)
		}
		if len(parts) > 0 {
			message.Content = parts
			filtered = append(filtered, message)
		}
	}
	return filtered
}

func thinkingPartRequiresReplay(part agentic.Part) bool {
	if part.Thinking == nil {
		return false
	}
	// Preserve provider-issued replay material (signatures, reasoning-item IDs,
	// or provider-specific details). Unsigned thinking text is presentation-only
	// and is deliberately omitted from persisted model history.
	return part.Thinking.Signature != "" || part.Thinking.ID != "" || len(part.Thinking.ProviderDetails) > 0
}

func (m *Model) reportAgentError(source string, err error) {
	if err == nil {
		return
	}
	slog.Error("agent turn failed", "source", source, "session_id", m.sessionID, "error", err)
	message := strings.Join(strings.Fields(err.Error()), " ")
	const maxVisibleErrorRunes = 260
	runes := []rune(message)
	if len(runes) > maxVisibleErrorRunes {
		message = string(runes[:maxVisibleErrorRunes]) + "… (full details in ~/.coder/logs/coder.log)"
	}
	m.addLog(m.theme.error.Render("Agent error: ") + message)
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
