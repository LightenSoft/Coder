package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
	costexplorer "github.com/ubpat16/coder/internal/cost"
	"github.com/ubpat16/coder/internal/notify"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/usage"
)

type ChatEngine interface {
	RunStream(ctx context.Context, conversationID, prompt string, history []agentic.Message) (*agentic.StreamResult, []string, error)
}

type SessionRecoverer interface {
	RecoverSession(ctx context.Context, conversationID string, history []agentic.Message) ([]agentic.Message, []string, error)
}

type SessionCloser interface {
	CloseSession(ctx context.Context, conversationID string) error
}

type Switcher func(provider, modelID string) (ChatEngine, error)

type Options struct {
	AppContext                 context.Context
	Engine                     ChatEngine
	Broker                     *approval.Broker
	Activity                   *activityevents.Broker
	PlanEvents                 <-chan session.PlanEvent
	Sessions                   *session.Store
	SessionID                  string
	ResumeAvailable            bool
	Workspace                  string
	Provider                   string
	Model                      string
	ConfigPath                 string
	Available                  []string
	SwitchModel                Switcher
	Planning                   bool
	AutoApproveFileMutations   bool
	ApprovalPolicy             string
	AutoApproveSafeCommands    bool
	AutoApproveCommandCount    int
	AutoApproveCommandProfiles []string
	AutoDetectCommandProfiles  bool
	Verbose                    bool
	CompactToolActivity        bool
	NotificationsEnabled       bool
	Notify                     func(context.Context, string, string) error
	Theme                      string
	CostService                *costexplorer.Service
	CostExportDir              string
}

type Model struct {
	appContext                  context.Context
	engine                      ChatEngine
	broker                      *approval.Broker
	activityBroker              *activityevents.Broker
	planEvents                  <-chan session.PlanEvent
	plan                        *session.Plan
	workflow                    *session.PlanningWorkflow
	planningFeedbackMode        bool
	pendingPlanningContinuation *planningDecisionContinuation
	planOpen                    bool
	planFocus                   bool
	planCursor                  int
	planSelectedTaskID          string
	planCursorTouched           bool
	planDetails                 bool
	planClockRunning            bool
	planViewport                viewport.Model
	planTaskLineOffsets         []int
	sessions                    *session.Store
	sessionChoices              []string // IDs in the most recently displayed /sessions order.
	// sessionID owns durable plans, decisions, and cost attribution. conversationID
	// identifies the active Agentic journal and changes when context is reset.
	sessionID      string
	conversationID string
	workspace      string
	provider       string
	modelName      string
	configPath     string
	available      []string
	costService    *costexplorer.Service
	costExportDir  string
	costView       bool
	costReport     *costexplorer.Report
	costFilter     usage.Filter
	costDimension  string
	switchModel    Switcher

	input                      textarea.Model
	conversation               viewport.Model
	activityViewport           viewport.Model
	executionViewport          viewport.Model
	execution                  *executionSession
	activities                 []ToolActivity
	activityOpen               bool
	activityCursor             int
	activityExpanded           map[string]bool
	width                      int
	height                     int
	log                        []string
	streaming                  strings.Builder
	thinking                   strings.Builder
	stream                     *agentic.StreamResult
	deferUIUpdates             bool
	conversationSyncPending    bool
	layoutPending              bool
	turnCtx                    context.Context
	cancelTurn                 context.CancelFunc
	pending                    *approval.Request
	approvalQueue              []approval.Request
	showDetails                bool
	showHelp                   bool
	busy                       bool
	recovering                 bool
	planning                   bool
	autoApproveFileMutations   bool
	approvalPolicy             string
	autoApproveSafeCommands    bool
	autoApproveCommandCount    int
	autoApproveCommandProfiles []string
	autoDetectCommandProfiles  bool
	verbose                    bool
	compactToolActivity        bool
	notificationsEnabled       bool
	notifier                   func(context.Context, string, string) error
	started                    time.Time
	turnFailed                 bool
	turnCancelled              bool
	historyCache               []agentic.Message
	theme                      theme
}

type streamReadyMsg struct {
	stream        *agentic.StreamResult
	indeterminate []string
	err           error
}

type streamEventsMsg struct {
	events []agentic.StreamEvent
	open   bool
}

type planEventMsg struct {
	event session.PlanEvent
	ok    bool
}

type planClockTickMsg struct{}

type costReportMsg struct {
	report    costexplorer.Report
	dimension string
	err       error
}

type costExportMsg struct {
	path string
	err  error
}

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

	conversationID := opts.SessionID
	if opts.Sessions != nil && opts.SessionID != "" {
		if storedID, loadErr := opts.Sessions.LoadConversationID(opts.SessionID); loadErr == nil {
			conversationID = storedID
		}
	}

	m := &Model{
		appContext: appContext,
		engine:     opts.Engine, broker: opts.Broker, activityBroker: opts.Activity, sessions: opts.Sessions,
		sessionID: opts.SessionID, conversationID: conversationID, workspace: opts.Workspace,
		provider: opts.Provider, modelName: opts.Model, configPath: opts.ConfigPath,
		available: opts.Available, switchModel: opts.SwitchModel, input: input,
		costService: opts.CostService, costExportDir: opts.CostExportDir,
		conversation:      viewport.New(viewport.WithWidth(80), viewport.WithHeight(12)),
		activityViewport:  viewport.New(viewport.WithWidth(80), viewport.WithHeight(1)),
		executionViewport: viewport.New(viewport.WithWidth(76), viewport.WithHeight(6)),
		planViewport:      viewport.New(viewport.WithWidth(36), viewport.WithHeight(12)),
		planEvents:        opts.PlanEvents,
		activityExpanded:  make(map[string]bool), activityCursor: -1,
		planning: opts.Planning, autoApproveFileMutations: opts.AutoApproveFileMutations,
		approvalPolicy: opts.ApprovalPolicy, autoApproveSafeCommands: opts.AutoApproveSafeCommands,
		autoApproveCommandCount:    opts.AutoApproveCommandCount,
		autoApproveCommandProfiles: append([]string(nil), opts.AutoApproveCommandProfiles...),
		autoDetectCommandProfiles:  opts.AutoDetectCommandProfiles,
		verbose:                    opts.Verbose,
		compactToolActivity:        opts.CompactToolActivity,
		notificationsEnabled:       opts.NotificationsEnabled, notifier: sender,
		theme: uiTheme,
	}

	m.conversation.SoftWrap = true
	m.planViewport.SoftWrap = true
	m.planViewport.MouseWheelEnabled = true
	m.conversation.FillHeight = true
	m.planViewport.FillHeight = true
	m.activityViewport.FillHeight = true
	m.executionViewport.FillHeight = true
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
		if m.pending == nil && m.execution == nil {
			m.activateApproval(msg.request)
		} else {
			m.approvalQueue = append(m.approvalQueue, msg.request)
			m.markToolAwaitingApproval(msg.request.Call)
		}
		m.refreshPlanViewport()
		cmds := []tea.Cmd{waitApproval(m.broker)}
		if notification := m.approvalNotification(msg.request); notification != nil {
			cmds = append(cmds, notification)
		}
		return m, tea.Batch(cmds...)

	case notificationDoneMsg:
		return m, nil

	case costReportMsg:
		if msg.err != nil {
			m.addLog(m.theme.warning.Render("Could not load cost report: ") + msg.err.Error())
			m.costView = false
			m.refreshConversation()
			return m, nil
		}
		m.costReport = &msg.report
		m.costDimension = msg.dimension
		m.costView = true
		m.conversation.SetContent(m.costExplorerView())
		m.conversation.GotoTop()
		return m, nil

	case costExportMsg:
		if msg.err != nil {
			m.addLog(m.theme.warning.Render("Could not export usage: ") + msg.err.Error())
		} else {
			m.addLog("Usage exported to " + msg.path)
		}
		return m, nil

	case activityEventMsg:
		m.handleActivityEvent(msg.event)
		if msg.event.Type != activityevents.EventOutput && msg.event.Type != activityevents.EventExecutionFinished && m.hasPlanPanel() && m.planOpen {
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
		if !m.hasPlanPanel() || !m.planOpen || !m.busy {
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

	case streamEventsMsg:
		if len(msg.events) > 0 {
			m.handleStreamEvents(msg.events)
		}
		if !msg.open {
			return m, m.finishTurn()
		}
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
			if err := closer.CloseSession(m.appContext, m.currentConversationID()); err != nil {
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
			m.pendingPlanningContinuation = nil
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
			// An explicit /continue already supplies the next model turn. Avoid
			// launching a second continuation for a decision made during recovery.
			m.pendingPlanningContinuation = nil
			return m, m.submit(m.continuationPrompt())
		}
		if continuation := m.resumePendingPlanningDecision(false); continuation != nil {
			return m, continuation
		}
		return m, nil

	case tea.KeyPressMsg:
		key := msg.String()
		if key == "f1" {
			m.showHelp = !m.showHelp
			m.resizeConversation()
			return m, nil
		}
		if m.costView && key == "esc" {
			m.costView = false
			m.refreshConversation()
			return m, nil
		}

		if m.execution != nil {
			switch key {
			case "pgup", "ctrl+u":
				m.executionViewport.PageUp()
				return m, nil
			case "pgdown", "ctrl+d":
				m.executionViewport.PageDown()
				return m, nil
			case "ctrl+home":
				m.executionViewport.GotoTop()
				return m, nil
			case "ctrl+end":
				m.executionViewport.GotoBottom()
				return m, nil
			case "ctrl+c":
				if m.cancelTurn != nil {
					m.turnCancelled = true
					m.cancelTurn()
					m.cancelTurn = nil
				}
				return m, nil
			case "enter", "esc":
				m.dismissExecution()
				return m, nil
			}
			// Do not lock the rest of the TUI while a command is running.
			// Unhandled keys continue through the normal navigation/composer path.
		}

		if handled, cmd := m.handlePlanningApprovalKey(msg); handled {
			return m, tea.Batch(cmd, m.ensurePlanClock())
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
				request := *m.pending
				if err := m.broker.Resolve(request, true); err != nil {
					m.addLog(m.theme.warning.Render("Could not approve tool: ") + err.Error())
					return m, nil
				}
				if isCommandExecution(request.Call.Name) {
					m.pending = nil
					m.beginExecution(request.Call)
					return m, nil
				}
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
			if len(m.sessionChoices) > 0 && !strings.HasPrefix(text, "/") {
				if _, err := strconv.Atoi(text); err == nil {
					// Immediately after /sessions, a bare serial number is a session
					// selection rather than a message to the model.
					return m, m.handleCommand("/resume " + text)
				}
				// Any other submitted text dismisses the transient picker so normal
				// conversation input is never intercepted later.
				m.sessionChoices = nil
			}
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

	// Route mouse input before the generic component update path. In
	// particular, scrolling must not call resizeConversation: that path
	// rebuilds the plan, transcript and full layout, which makes every wheel
	// tick disproportionately expensive on long sessions.
	if wheel, ok := msg.(tea.MouseWheelMsg); ok {
		return m, m.handleMouseWheel(wheel)
	}
	switch msg.(type) {
	case tea.MouseMotionMsg, tea.MouseClickMsg, tea.MouseReleaseMsg:
		// Coder currently has no click/drag interactions. Ignore these events
		// rather than sending them through textarea and layout recalculation.
		return m, nil
	}

	if _, isKey := msg.(tea.KeyPressMsg); !isKey {
		if m.planFocus && m.hasPlanPanel() {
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

func (m *Model) handleMouseWheel(msg tea.MouseWheelMsg) tea.Cmd {
	if m.execution != nil {
		var cmd tea.Cmd
		m.executionViewport, cmd = m.executionViewport.Update(msg)
		return cmd
	}
	mouse := msg.Mouse()
	if m.planViewportContains(mouse.X, mouse.Y) {
		var cmd tea.Cmd
		m.planViewport, cmd = m.planViewport.Update(msg)
		return cmd
	}

	// Activity is the final section in the layout. Route wheel events only to
	// its scrollable body; the header and footer remain inert.
	if m.activityOpen && m.height > 0 {
		activityTop := m.height - lipgloss.Height(m.activityView())
		activityBodyTop := activityTop + lipgloss.Height(m.activityHeaderView())
		if mouse.Y >= activityBodyTop && mouse.Y < activityBodyTop+m.activityViewport.Height() {
			var cmd tea.Cmd
			m.activityViewport, cmd = m.activityViewport.Update(msg)
			return cmd
		}
	}

	conversationTop := lipgloss.Height(m.headerView())
	if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() && !m.planFocus {
		conversationTop += lipgloss.Height(m.planSummaryView())
	}
	if mouse.Y < conversationTop || mouse.Y >= conversationTop+m.conversation.Height() {
		return nil
	}
	if m.planVisibleInSplit() && mouse.X >= m.conversation.Width() {
		// The separator and plan pane do not belong to the conversation.
		return nil
	}
	if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() && m.planFocus {
		// The dedicated narrow plan view owns the entire main viewport. Its
		// actual area was handled by planViewportContains above.
		return nil
	}

	var cmd tea.Cmd
	m.conversation, cmd = m.conversation.Update(msg)
	return cmd
}

func (m *Model) View() tea.View {
	content := m.renderContent()
	if m.width > 0 && m.height > 0 {
		// Bubble Tea renders exactly the content supplied by the application; it
		// does not stretch a short view to the terminal dimensions. Apply an
		// explicit full-viewport frame so unused rows and columns are owned by
		// Coder rather than appearing as a gap below or beside the UI.
		content = lipgloss.NewStyle().Width(m.width).Height(m.height).Render(content)
	}

	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = "Coder"

	return v
}

// renderContent composes the visible TUI sections without applying the
// terminal-sized outer frame. resizeConversation uses the same composition to
// reconcile the viewport height against the actual rendered component sizes.
func (m *Model) renderContent() string {
	parts := []string{m.headerView()}

	if m.costView {
		parts = append(parts, m.conversation.View())
	} else if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() && m.planFocus {
		parts = append(parts, m.planViewport.View())
	} else if m.planVisibleInSplit() {
		separatorLines := strings.TrimSuffix(strings.Repeat("│\n", m.conversation.Height()), "\n")
		separator := lipgloss.NewStyle().Foreground(lipgloss.Color("240")).Render(separatorLines)
		parts = append(parts, lipgloss.JoinHorizontal(lipgloss.Top, m.conversation.View(), separator, m.planViewport.View()))
	} else {
		if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() {
			parts = append(parts, m.planSummaryView())
		}
		parts = append(parts, m.conversation.View())
	}

	if approval := m.approvalPaneView(); approval != "" {
		parts = append(parts, approval)
	}
	if decision := m.planningDecisionView(); decision != "" {
		parts = append(parts, decision)
	}
	if help := m.helpView(); help != "" {
		parts = append(parts, help)
	}

	parts = append(parts, m.composerView(), m.statusView(), m.activityView())
	return strings.Join(parts, "\n")
}

func (m *Model) costExplorerView() string {
	var b strings.Builder
	b.WriteString(m.theme.title.Render("COST EXPLORER") + "\n")
	if m.costReport == nil {
		b.WriteString(m.theme.muted.Render("Loading usage records…"))
		return b.String()
	}
	report := m.costReport
	b.WriteString(fmt.Sprintf("Known estimated spend  $%.6f USD     Requests  %d     Tokens  %s\n",
		report.EstimatedSpendUSD, report.Requests, formatTokenCount(report.TotalTokens)))
	b.WriteString(fmt.Sprintf("Input  %s   Output  %s   Cached input  %s   Cache write  %s   Reasoning  %s\n",
		formatTokenCount(report.InputTokens), formatTokenCount(report.OutputTokens),
		formatTokenCount(report.CachedInputTokens), formatTokenCount(report.CacheWriteInputTokens),
		formatTokenCount(report.ReasoningTokens)))
	b.WriteString(fmt.Sprintf("Tracked tasks  %d   Average fully known task cost  $%.6f (%d tasks)\n", report.TrackedTasks, report.AverageTaskCostUSD, report.AverageCostTasks))
	if m.costDimension == "cache" {
		savingsLabel := "not available (no priced usage)"
		if report.CacheSavingsKnownRequests > 0 {
			savingsLabel = fmt.Sprintf("$%.6f", report.CacheSavingsUSD)
		}
		b.WriteString("\n" + m.theme.title.Render("PROMPT CACHE PERFORMANCE") + "\n")
		b.WriteString(fmt.Sprintf("Cache hit rate  %.2f%%   Cache reads  %s tokens (%d requests)   Cache writes  %s tokens (%d requests)\n",
			report.CacheHitRate, formatTokenCount(report.CachedInputTokens), report.CacheReadRequests,
			formatTokenCount(report.CacheWriteInputTokens), report.CacheWriteRequests))
		b.WriteString(fmt.Sprintf("Input cost without cache  $%.6f   Actual priced input cost  $%.6f\n",
			report.NoCacheInputCostUSD, report.ActualInputCostUSD))
		b.WriteString(fmt.Sprintf("Net estimated cache savings  %s   (based on %d priced requests; negative means cache premiums exceeded savings)\n",
			savingsLabel, report.CacheSavingsKnownRequests))
	}
	b.WriteString(fmt.Sprintf("Successful  %d   Failed  %d   Local/no-charge  %d\n",
		report.SucceededRequests, report.FailedRequests, report.NoChargeRequests))
	if report.UnknownPricingRequests > 0 {
		pricingPath := "~/.coder/pricing.toml"
		if m.configPath != "" {
			pricingPath = filepath.Join(filepath.Dir(m.configPath), "pricing.toml")
		}
		b.WriteString(m.theme.warning.Render(fmt.Sprintf("Unknown pricing: %d request(s); excluded from known spend. Add exact provider/model rates to %s.\n", report.UnknownPricingRequests, pricingPath)))
	}
	if report.UnavailableUsageRequests > 0 {
		b.WriteString(m.theme.warning.Render(fmt.Sprintf("Usage unavailable: %d request(s); cost cannot be estimated.\n", report.UnavailableUsageRequests)))
	}
	if m.costDimension != "cache" {
		for _, model := range report.ByModel {
			if model.KnownCostRequests > 0 {
				b.WriteString(fmt.Sprintf("Highest known spend model  %s  ($%.6f)\n", model.Key, model.EstimatedSpendUSD))
				break
			}
		}
	}
	b.WriteString("\n" + m.theme.title.Render("SPENDING TREND") + "\n")
	trend := report.ByDay
	if len(trend) > 7 {
		trend = trend[len(trend)-7:]
	}
	if len(trend) == 0 {
		b.WriteString(m.theme.muted.Render("No recorded requests in this period.\n"))
	} else {
		for _, day := range trend {
			barLength := 0
			if report.EstimatedSpendUSD > 0 {
				barLength = int(day.EstimatedSpendUSD / report.EstimatedSpendUSD * 24)
			}
			barLength = min(24, max(0, barLength))
			b.WriteString(fmt.Sprintf("%-10s %-24s $%.6f  (%d requests)\n", day.Key, strings.Repeat("▰", barLength), day.EstimatedSpendUSD, day.Requests))
		}
	}
	heading := "USAGE BY " + strings.ToUpper(m.costDimension)
	if m.costDimension == "cache" {
		heading = "CACHE PERFORMANCE BY MODEL"
	}
	b.WriteString("\n" + m.theme.title.Render(heading) + "\n")
	var groups []costexplorer.Aggregate
	switch m.costDimension {
	case "provider":
		groups = report.ByProvider
	case "session":
		groups = report.BySession
	case "task":
		groups = report.ByTask
	default:
		groups = report.ByModel
	}
	if len(groups) == 0 {
		b.WriteString(m.theme.muted.Render("No usage records found.\n"))
	} else {
		for i, group := range groups {
			if i >= 6 {
				b.WriteString(m.theme.muted.Render(fmt.Sprintf("… and %d more\n", len(groups)-i)))
				break
			}
			label := group.Key
			if len(label) > 34 {
				label = label[:31] + "…"
			}
			if m.costDimension == "cache" {
				hitRate := 0.0
				if group.InputTokens > 0 {
					hitRate = float64(group.CachedInputTokens) / float64(group.InputTokens) * 100
				}
				savings := "unknown"
				if group.KnownCostRequests > 0 {
					savings = fmt.Sprintf("$%.6f", group.CacheSavingsUSD)
				}
				b.WriteString(fmt.Sprintf("%-34s %7.2f%% hit  read %8s  write %8s  net %s\n",
					label, hitRate, formatTokenCount(group.CachedInputTokens), formatTokenCount(group.CacheWriteInputTokens), savings))
				continue
			}
			costLabel := "unknown"
			if group.KnownCostRequests > 0 {
				costLabel = fmt.Sprintf("known $%.6f", group.EstimatedSpendUSD)
			}
			b.WriteString(fmt.Sprintf("%-34s %7d req  %9s tokens  %s",
				label, group.Requests, formatTokenCount(group.TotalTokens), costLabel))
			if group.UnknownPricingRequests > 0 {
				b.WriteString(m.theme.warning.Render(fmt.Sprintf("  %d unpriced", group.UnknownPricingRequests)))
			}
			if group.UnavailableUsageRequests > 0 {
				b.WriteString(m.theme.warning.Render(fmt.Sprintf("  %d usage unavailable", group.UnavailableUsageRequests)))
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("\n" + m.theme.muted.Render("Filters: /cost --from YYYY-MM-DD --to YYYY-MM-DD --provider openai --model <id> --session <id> --task <id>"))
	return b.String()
}

func formatTokenCount(value int64) string {
	if value >= 1_000_000 {
		return fmt.Sprintf("%.2fM", float64(value)/1_000_000)
	}
	if value >= 1_000 {
		return fmt.Sprintf("%.1fK", float64(value)/1_000)
	}
	return fmt.Sprintf("%d", value)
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
	if m.costView {
		statusText = "cost explorer  ·  Esc return  ·  /cost [today|month|providers|models|sessions|tasks|cache|export]"
	}
	if m.plan != nil || m.workflow != nil {
		switch {
		case m.planFocus:
			statusText += "  ·  ↑/↓ tasks  ·  Enter details  ·  PgUp/PgDn scroll  ·  Esc return"
		case m.planNarrowMode():
			statusText += "  ·  Ctrl+P view plan"
		case m.planOpen:
			statusText += "  ·  Ctrl+P hide plan  ·  Tab focus plan  ·  mouse wheel scroll"
		default:
			statusText += "  ·  Ctrl+P show plan"
		}
	}
	if m.hasPlanningDecision() && !m.planningFeedbackMode {
		statusText += "  ·  A accept | R reject | S suggest changes"
	}
	if m.planningFeedbackMode {
		statusText = "planning feedback  ·  Ctrl+S submit  ·  Esc cancel  ·  " + statusText
	}
	if m.recovering {
		statusText = "recovering checkpoint…  ·  " + statusText
	}

	if m.activityOpen {
		statusText += "  ·  Ctrl+O details  ·  Ctrl+J/K select"
	}

	if !m.costView {
		if m.planFocus && m.planViewport.TotalLineCount() > m.planViewport.Height() {
			statusText += fmt.Sprintf("  ·  plan %.0f%%", m.planViewport.ScrollPercent()*100)
		} else if m.conversation.TotalLineCount() > m.conversation.Height() {
			statusText += fmt.Sprintf("  ·  %.0f%%", m.conversation.ScrollPercent()*100)
		}
	}

	return lipgloss.NewStyle().Width(max(1, m.width)).Render(m.theme.muted.Render(statusText))
}

func (m *Model) helpView() string {
	if !m.showHelp {
		return ""
	}
	content := m.theme.assistant.Render("Keyboard shortcuts") + "\n" +
		"Ctrl+S send  ·  Enter newline  ·  Esc stop/reject  ·  Ctrl+T activity  ·  Ctrl+P plan\n" +
		m.theme.muted.Render("Planning decisions: A accept  ·  R reject  ·  S suggest changes") + "\n" +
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
		"move_file":   "Move file",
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
	if m.pending.RiskLevel != "" {
		level := strings.ToUpper(m.pending.RiskLevel) + " RISK"
		style := m.theme.warning
		if m.pending.RiskLevel == "high" {
			style = m.theme.error
		}
		b.WriteString(style.Render(level) + " · " + m.pending.RiskReason + "\n")
	}

	if m.showDetails {
		input, _ := json.MarshalIndent(m.pending.Call.Input, "│ ", "  ")
		b.WriteString(string(input) + "\n")
	} else {
		b.WriteString(m.theme.muted.Render("Press E to inspect arguments") + "\n")
	}
	b.WriteString(strings.Join([]string{m.theme.warning.Render("[Y] Approve once"), m.theme.muted.Render("[N] Reject"), m.theme.muted.Render("[E] Details")}, " | "))
	return m.theme.approval.Width(max(1, m.width-4)).Render(b.String())
}

// resizeConversation reserves terminal rows for the header, approval details,
// composer, status line, and Activity panel. The viewport receives every
// remaining row.
func (m *Model) resizeConversation() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	if m.deferUIUpdates {
		m.layoutPending = true
		return
	}

	wasAtBottom := m.conversation.AtBottom()
	m.input.SetWidth(max(1, m.width-4))
	m.updateExecutionViewport()
	m.updateActivityViewportHeight()

	reserved := lipgloss.Height(m.headerView()) +
		lipgloss.Height(m.composerView()) +
		lipgloss.Height(m.statusView()) +
		lipgloss.Height(m.activityView())

	if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() && !m.planFocus {
		reserved += lipgloss.Height(m.planSummaryView())
	}
	if approval := m.approvalPaneView(); approval != "" {
		reserved += lipgloss.Height(approval)
	}
	if decision := m.planningDecisionView(); decision != "" {
		reserved += lipgloss.Height(decision)
	}
	if help := m.helpView(); help != "" {
		reserved += lipgloss.Height(help)
	}

	// View joins its visible sections with newline separators. Reserve those
	// rows too, otherwise the last section can spill below the terminal.
	separators := 4 // header, main viewport, composer, status, activity
	if m.hasPlanPanel() && m.planOpen && m.planNarrowMode() && !m.planFocus {
		separators++ // compact plan summary is an additional section
	}
	if m.approvalPaneView() != "" {
		separators++
	}
	if m.planningDecisionView() != "" {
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
		if m.hasPlanPanel() && m.planOpen && m.planFocus {
			m.planViewport.SetWidth(max(1, m.width-2))
			m.planViewport.SetHeight(conversationHeight)
		} else {
			m.planViewport.SetWidth(max(1, m.width))
			m.planViewport.SetHeight(conversationHeight)
		}
	}
	m.setMainViewportHeight(conversationHeight)
	m.refreshPlanViewport()
	m.syncConversation(wasAtBottom)
	m.fitMainViewportToTerminal(wasAtBottom)
}

func (m *Model) setMainViewportHeight(height int) {
	height = max(1, height)
	m.conversation.SetHeight(height)
	m.planViewport.SetHeight(height)
}

// fitMainViewportToTerminal corrects any one-row drift caused by wrapped
// borders, terminal-width-dependent components, or optional panels. The main
// viewport is the flexible region, so it absorbs the difference while the
// composer and status/activity footer remain anchored to the bottom.
func (m *Model) fitMainViewportToTerminal(followOutput bool) {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	for attempt := 0; attempt < 4; attempt++ {
		actualHeight := lipgloss.Height(m.renderContent())
		delta := m.height - actualHeight
		if delta == 0 {
			break
		}
		current := m.conversation.Height()
		updated := max(1, current+delta)
		if updated == current {
			break
		}
		m.setMainViewportHeight(updated)
		m.refreshPlanViewport()
		m.syncConversation(followOutput)
	}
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
	// The Cost Explorer temporarily owns the conversation viewport. Incoming
	// stream/activity refreshes must not replace its report with chat content;
	// refreshConversation restores the latest transcript when the view closes.
	if m.costView {
		return
	}
	if m.deferUIUpdates {
		m.conversationSyncPending = true
		return
	}
	m.conversation.SetContent(m.conversationContent())

	if followOutput || m.conversation.TotalLineCount() <= m.conversation.Height() {
		m.conversation.GotoBottom()
	}
}

func (m *Model) refreshConversation() {
	m.syncConversation(m.conversation.AtBottom())
}

func (m *Model) submit(prompt string) tea.Cmd {
	return m.submitPrompt(prompt, true)
}

// submitPlanningContinuation starts an application-triggered planning turn.
// Its control prompt is included in the model protocol history, but is not
// written to Coder's user-visible transcript or presented as a user message.
func (m *Model) submitPlanningContinuation(prompt string) tea.Cmd {
	return m.submitPrompt(prompt, false)
}

func (m *Model) submitPrompt(prompt string, userVisible bool) tea.Cmd {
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
	if userVisible {
		m.appendUserTranscript(prompt)
		if m.sessions != nil {
			if err := m.sessions.Append(m.sessionID, session.Record{Type: "user", Content: prompt}); err != nil {
				m.addLog(m.theme.warning.Render("Transcript persistence error: ") + err.Error())
			}
		}
	}

	if userVisible && m.planning && likelyComplex(prompt) {
		prompt = "For this multi-step request, first inspect the relevant codebase using read-only tools. Then create or retrieve the durable recommendation workflow with planning_start. Present meaningful architecture and implementation recommendations one at a time with planning_propose_recommendation, waiting for my explicit decision after each. Once a decision is persisted, continue automatically without asking me to repeat or confirm it. Consider each remaining material design decision and present it for review. Do not create the final task plan until no further material recommendation remains, all recommendations have been reviewed, and planning_finalize_recommendations succeeds. Then create the final implementation plan with plan_create without waiting for another instruction, and wait for my separate approval before implementation. Do not modify workspace files or execute commands during either planning approval stage.\n\nUser request: " + prompt
	}

	ctx, cancel := context.WithCancel(m.appContext)
	ctx = session.WithID(ctx, m.sessionID)
	ctx = usage.WithRunID(ctx, fmt.Sprintf("%s-%d", m.sessionID, m.started.UnixNano()))
	if m.plan != nil {
		for _, task := range m.plan.Tasks {
			if task.Status == session.TaskInProgress {
				ctx = usage.WithTaskID(ctx, task.ID)
				break
			}
		}
	}
	m.turnCtx, m.cancelTurn = ctx, cancel
	conversationID := m.currentConversationID()
	history := m.history()

	run := func() tea.Msg {
		stream, indeterminate, err := m.engine.RunStream(ctx, conversationID, prompt, history)
		return streamReadyMsg{stream: stream, indeterminate: indeterminate, err: err}
	}
	m.refreshPlanViewport()
	if planClock := m.ensurePlanClock(); planClock != nil {
		return tea.Batch(run, planClock)
	}
	return run
}

func (m *Model) currentConversationID() string {
	if m.conversationID != "" {
		return m.conversationID
	}
	return m.sessionID
}

func (m *Model) history() []agentic.Message {
	if len(m.historyCache) > 0 {
		return m.historyCache
	}
	if m.sessions == nil || m.sessionID == "" {
		return nil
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
	followOutput := m.conversation.AtBottom()
	m.applyStreamEvent(event)
	if event.Type == agentic.StreamEventTextDelta || event.Type == agentic.StreamEventThinkingDelta {
		m.syncConversation(followOutput)
	}
}

// handleStreamEvents applies a short burst of provider events as one UI update.
// Stream transports commonly emit many tiny text deltas; rebuilding and
// re-wrapping the entire transcript for every delta makes rendering quadratic
// in response length. Deferring viewport/layout updates keeps the stream
// responsive while preserving event order and the user's scroll position.
func (m *Model) handleStreamEvents(events []agentic.StreamEvent) {
	if len(events) == 0 {
		return
	}
	followOutput := m.conversation.AtBottom()
	m.deferUIUpdates = true
	m.conversationSyncPending = false
	m.layoutPending = false
	for _, event := range events {
		if event.Type == agentic.StreamEventTextDelta || event.Type == agentic.StreamEventThinkingDelta {
			m.conversationSyncPending = true
		}
		m.applyStreamEvent(event)
	}
	m.deferUIUpdates = false

	if m.layoutPending {
		m.layoutPending = false
		m.conversationSyncPending = false
		m.resizeConversation()
		return
	}
	if m.conversationSyncPending {
		m.conversationSyncPending = false
		m.syncConversation(followOutput)
	}
}

func (m *Model) applyStreamEvent(event agentic.StreamEvent) {
	switch event.Type {
	case agentic.StreamEventTextDelta:
		// Keep text and thinking segments in stream order. When text resumes
		// after a thinking block, commit the thinking block to the transient
		// display log before rendering the new text segment.
		m.flushThinking()
		m.streaming.WriteString(event.Delta)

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
	// A command handler completes before Agentic can close the turn. If the
	// command-specific or generic lifecycle event was lost, do not leave the
	// execution pane permanently in its running state. Preserve uncertainty
	// rather than claiming that the process succeeded.
	if m.execution != nil && (m.execution.status == ToolActivityRunning || m.execution.status == ToolActivityQueued) {
		message := "The agent turn ended before Coder received the command completion event."
		if wasCancelled {
			message = "The agent turn was interrupted before command completion could be confirmed."
		} else if wasFailed {
			message = "The agent turn failed before command completion could be confirmed."
		}
		m.finishExecution(m.execution.callID, ToolActivityFinished, message)
	}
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
	// Planning tools can advance durable task state during the turn. Reload
	// the workflow and plan before reconciling a pending approval continuation
	// so we do not start a duplicate run or leave the plan panel stale.
	m.reloadPlanFromStore()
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

	// If a user decision arrived while this turn was active, the current run
	// may have been waiting at the planning gate and resumed successfully. If
	// the run nevertheless ended without producing the next durable workflow
	// state, start one application-triggered continuation. This closes the
	// race where the model had already finished before the decision arrived.
	if continuation := m.resumePendingPlanningDecision(wasFailed || wasCancelled); continuation != nil {
		return continuation
	}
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

const (
	streamEventBatchWindow = 33 * time.Millisecond
	maxStreamBatchEvents   = 128
)

func waitStream(events <-chan agentic.StreamEvent) tea.Cmd {
	return func() tea.Msg {
		return collectStreamEvents(events, streamEventBatchWindow, maxStreamBatchEvents)
	}
}

// collectStreamEvents waits for the first event, then drains a bounded burst
// for at most one frame interval. It returns immediately when the channel is
// closed or the batch cap is reached, so shutdown and high-volume streams do
// not get stuck behind the coalescing timer.
func collectStreamEvents(events <-chan agentic.StreamEvent, window time.Duration, maxEvents int) streamEventsMsg {
	if events == nil {
		return streamEventsMsg{}
	}
	if maxEvents <= 0 {
		maxEvents = 1
	}
	first, open := <-events
	if !open {
		return streamEventsMsg{}
	}
	batch := make([]agentic.StreamEvent, 1, min(maxEvents, 16))
	batch[0] = first
	if maxEvents <= 1 {
		return streamEventsMsg{events: batch, open: true}
	}
	if window <= 0 {
		window = streamEventBatchWindow
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	for len(batch) < maxEvents {
		select {
		case event, ok := <-events:
			if !ok {
				return streamEventsMsg{events: batch, open: false}
			}
			batch = append(batch, event)
		case <-timer.C:
			return streamEventsMsg{events: batch, open: true}
		}
	}
	return streamEventsMsg{events: batch, open: true}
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
