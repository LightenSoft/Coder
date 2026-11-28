package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
)

func TestNewToolActivityReturnsPointerToStoredValue(t *testing.T) {
	m := &Model{}
	item := m.newToolActivity("call-1", "read_file")
	if item == nil {
		t.Fatal("newToolActivity returned nil")
	}
	if len(m.activities) != 1 {
		t.Fatalf("stored activities = %d, want 1", len(m.activities))
	}
	item.Status = ToolActivityRunning
	if got := m.activities[0].Status; got != ToolActivityRunning {
		t.Fatalf("stored activity status = %q, want %q", got, ToolActivityRunning)
	}
}

func TestToolActivityIsSeparateFromConversationTranscript(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project", Provider: "lm_studio", Model: "test-model"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	before := len(m.log)
	modelHistory := []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "prior model context")}
	m.historyCache = append([]agentic.Message(nil), modelHistory...)

	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventStarted, CallID: "call-1", Name: "read_file",
		Arguments: `{"path":"internal/app.go"}`,
	})
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventCompleted, CallID: "call-1", Name: "read_file",
		Result: `{"content":"source code"}`,
	})

	if len(m.log) != before {
		t.Fatalf("activity event changed conversation log length from %d to %d", before, len(m.log))
	}
	if strings.Contains(m.conversation.GetContent(), "read_file") {
		t.Fatal("tool activity leaked into the conversation viewport")
	}
	if len(m.activities) != 1 || m.activities[0].Status != ToolActivityCompleted {
		t.Fatalf("activity state = %#v, want one completed tool", m.activities)
	}
	if len(m.historyCache) != len(modelHistory) || m.historyCache[0].GetTextContent() != modelHistory[0].GetTextContent() {
		t.Fatalf("tool activity changed LLM conversation history: %#v", m.historyCache)
	}
}

func TestFailedToolAutomaticallyExpandsActivityPanel(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventFailed, CallID: "call-failed", Name: "run_command", Error: "exit status 1",
	})

	if !m.activityOpen {
		t.Fatal("Activity panel should expand automatically on a tool failure")
	}
	if !m.activityExpanded["call-failed"] {
		t.Fatal("failed tool details should be expanded automatically")
	}
	if !strings.Contains(m.activityView(), "exit status 1") {
		t.Fatal("expanded Activity panel does not show the failure detail")
	}
}

func TestActivityPanelUsesAvailableHeightAndCanCollapse(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	collapsedHeight := m.conversation.Height()

	m.activities = []ToolActivity{{ID: "call-1", CallID: "call-1", Name: "read_file", Status: ToolActivityCompleted}}
	m.activityOpen = true
	m.activityExpanded = map[string]bool{"call-1": true}
	m.refreshActivityViewport(true)
	m.resizeConversation()

	if got := lipgloss.Height(m.View().Content); got != 30 {
		t.Fatalf("expanded rendered view height = %d, want terminal height 30", got)
	}
	if m.conversation.Height() >= collapsedHeight {
		t.Fatalf("conversation viewport height = %d, want less than collapsed height %d while Activity is expanded", m.conversation.Height(), collapsedHeight)
	}

	m.activityOpen = false
	m.resizeConversation()
	if got := lipgloss.Height(m.View().Content); got != 30 {
		t.Fatalf("collapsed rendered view height = %d, want terminal height 30", got)
	}
}

func TestConversationViewportUsesFullHeightWithApprovalAndActivity(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	request := approval.Request{Call: agentic.ToolUse{ID: "call-approval", Name: "run_command", Input: map[string]any{"command": "go test ./..."}}}
	m.activateApproval(request)
	m.activities = append(m.activities, ToolActivity{ID: "call-done", Name: "read_file", Status: ToolActivityCompleted})
	m.activityOpen = true
	m.refreshActivityViewport(true)
	m.resizeConversation()

	if got := lipgloss.Height(m.View().Content); got != 40 {
		t.Fatalf("rendered view height with approval and Activity = %d, want terminal height 40", got)
	}
}

func TestActivityKeyTogglesPanelAndDetails(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.activities = []ToolActivity{{ID: "call-1", CallID: "call-1", Name: "read_file", Status: ToolActivityCompleted}}
	m.activityCursor = 0

	if !m.handleActivityKey("ctrl+t") || !m.activityOpen {
		t.Fatal("Ctrl+T should expand the Activity panel")
	}
	if !m.handleActivityKey("ctrl+o") || !m.activityExpanded["call-1"] {
		t.Fatal("Ctrl+O should expand the selected tool details")
	}
	if !m.handleActivityKey("ctrl+t") || m.activityOpen {
		t.Fatal("Ctrl+T should collapse the Activity panel")
	}
}

func TestActivitySelectionMovesOneItemAtATime(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.activities = []ToolActivity{
		{ID: "call-1", Name: "list_files", Status: ToolActivityCompleted},
		{ID: "call-2", Name: "read_file", Status: ToolActivityCompleted},
		{ID: "call-3", Name: "run_command", Status: ToolActivityCompleted},
	}
	m.activityCursor = 0

	if !m.handleActivityKey("ctrl+j") {
		t.Fatal("Ctrl+J should be handled by Activity")
	}
	if m.activityCursor != 1 {
		t.Fatalf("activity cursor after one Ctrl+J = %d, want 1", m.activityCursor)
	}
	if !m.handleActivityKey("ctrl+k") || m.activityCursor != 0 {
		t.Fatalf("activity cursor after Ctrl+K = %d, want 0", m.activityCursor)
	}
}

func TestActivityViewportPreservesScrollPositionDuringNewEvents(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m.activityOpen = true
	for i := 0; i < 20; i++ {
		m.activities = append(m.activities, ToolActivity{
			ID: fmt.Sprintf("call-%02d", i), CallID: fmt.Sprintf("call-%02d", i),
			Name: "read_file", Status: ToolActivityCompleted,
		})
	}
	m.activityCursor = len(m.activities) - 1
	m.refreshActivityViewport(true)
	m.activityViewport.PageUp()
	offset := m.activityViewport.YOffset()
	if offset == 0 {
		t.Fatal("test setup did not scroll the Activity viewport")
	}

	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventStarted, CallID: "call-new", Name: "search_files",
		Arguments: `{"query":"TODO"}`,
	})
	if got := m.activityViewport.YOffset(); got != offset {
		t.Fatalf("Activity scroll offset after a new event = %d, want preserved offset %d", got, offset)
	}
}

func TestSuspendedToolActivityHasDistinctStatus(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventSuspended, CallID: "call-suspended", Name: "wait_for_input",
	})
	if len(m.activities) != 1 || m.activities[0].Status != ToolActivitySuspended {
		t.Fatalf("suspended activity = %#v", m.activities)
	}
}

func TestApprovedCommandStreamsInTransientApprovalPane(t *testing.T) {
	broker := approval.NewBroker()
	m := New(Options{Workspace: "/workspace/project", Broker: broker})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})

	request := approval.Request{
		Call: agentic.ToolUse{
			ID: "call-command", Name: "run_command",
			Input: map[string]any{"command": "go test ./..."},
		},
		Reply: make(chan bool, 1),
	}
	m.pending = &request
	beforeLog := len(m.log)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	if approved := <-request.Reply; !approved {
		t.Fatal("command approval reply = false, want true")
	}
	if m.pending != nil || m.execution == nil {
		t.Fatalf("after command approval pending=%v execution=%#v; want execution viewer", m.pending, m.execution)
	}
	if view := m.executionView(); !plainContains(view, "Command running") || !plainContains(view, "go test ./...") {
		t.Fatalf("execution viewer does not show running command:\n%s", view)
	}

	startedAt := m.execution.startedAt
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventStarted, CallID: "call-command", Name: "run_command", At: startedAt.Add(-time.Second),
	})
	if !m.execution.startedAt.Equal(startedAt) {
		t.Fatal("late started event overwrote the approval-to-execution start time")
	}
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventOutput, CallID: "call-command", Output: "ok  example/project  0.42s\n",
	})
	if view := m.executionView(); !plainContains(view, "0.42s") {
		t.Fatalf("execution viewer did not show streamed output:\n%s", view)
	}
	m.handleActivityEvent(activityevents.Event{Type: activityevents.EventCompleted, CallID: "call-command", Name: "run_command", Result: `{"output":"ok  example/project  0.42s\n"}`})
	if len(m.activities) != 1 || m.activities[0].Result != "" {
		t.Fatalf("command output was retained in Activity details: %#v", m.activities)
	}
	if view := m.executionView(); !plainContains(view, "Command completed") || !plainContains(view, "Finished in") {
		t.Fatalf("execution viewer did not show completion:\n%s", view)
	}
	if len(m.log) != beforeLog {
		t.Fatalf("streamed execution output changed conversation log length from %d to %d", beforeLog, len(m.log))
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.execution != nil {
		t.Fatal("completed execution viewer should dismiss with Esc")
	}
}

func TestCommandExecutionFinishedEventClosesViewer(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.execution = &executionSession{
		callID: "call-finished", name: "run_command",
		status: ToolActivityRunning, startedAt: time.Now(),
	}

	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventExecutionFinished, CallID: "call-finished",
		Output: "command output from final capture\n", Succeeded: true,
	})
	if m.execution.status != ToolActivityCompleted {
		t.Fatalf("execution status = %q, want completed", m.execution.status)
	}
	if view := m.executionView(); !plainContains(view, "Command completed") || !plainContains(view, "command output from final capture") {
		t.Fatalf("execution viewer did not reconcile output and completion:\n%s", view)
	}
}

func TestRunningExecutionDoesNotLockOtherTUIKeys(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.execution = &executionSession{callID: "call-running", name: "run_command", status: ToolActivityRunning}
	m.activities = []ToolActivity{{ID: "call-running", CallID: "call-running", Name: "run_command", Status: ToolActivityRunning}}
	m.activityCursor = 0

	m.Update(tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if !m.activityOpen {
		t.Fatal("Ctrl+T should still open Activity while a command is running")
	}
}

func TestGenericToolCompletionDoesNotOverwriteFailedCommandStatus(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.execution = &executionSession{
		callID: "call-failed", name: "run_command", status: ToolActivityFailed,
		err: "exit status 7",
	}
	m.activities = []ToolActivity{{
		ID: "call-failed", CallID: "call-failed", Name: "run_command",
		Status: ToolActivityFailed, Error: "exit status 7",
	}}

	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventCompleted, CallID: "call-failed", Name: "run_command",
	})

	item := m.findToolActivity("call-failed")
	if item == nil || item.Status != ToolActivityFailed || item.Error != "exit status 7" {
		t.Fatalf("command activity = %#v, want failed status and exit error", item)
	}
	if m.execution.status != ToolActivityFailed {
		t.Fatalf("execution status = %q, want failed", m.execution.status)
	}
}

func TestCommandExecutionPaneFallsBackToFinalToolResult(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.execution = &executionSession{
		callID: "call-final-result", name: "run_command",
		status: ToolActivityRunning, startedAt: time.Now(),
	}
	result := activityevents.FormatPayload(agentic.ToolExecutionResult{
		ToolUseID: "call-final-result", ToolName: "run_command",
		Content: map[string]any{"output": "fallback command output\n", "truncated": false},
	})
	m.handleActivityEvent(activityevents.Event{
		Type: activityevents.EventCompleted, CallID: "call-final-result",
		Name: "run_command", Result: result,
	})
	if view := m.executionView(); !plainContains(view, "fallback command output") || !plainContains(view, "Command completed") {
		t.Fatalf("execution viewer did not recover output from the final tool result:\n%s", view)
	}
}

func TestCommandExecutionPaneRedactsSecretsAcrossOutputChunks(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.execution = &executionSession{callID: "call-secret", name: "run_command", status: ToolActivityRunning, startedAt: time.Now()}
	m.handleActivityEvent(activityevents.Event{Type: activityevents.EventOutput, CallID: "call-secret", Output: "password=hunter"})
	m.handleActivityEvent(activityevents.Event{Type: activityevents.EventOutput, CallID: "call-secret", Output: "2\n"})
	view := m.executionView()
	if plainContains(view, "hunter2") || !plainContains(view, "[REDACTED]") {
		t.Fatalf("streamed output did not redact a secret split across chunks:\n%s", view)
	}
}

func TestCommandExecutionPaneDefersQueuedApprovalUntilDismissed(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project", Broker: approval.NewBroker()})
	m.execution = &executionSession{callID: "running", name: "run_command", status: ToolActivityRunning}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	queued := approval.Request{Call: agentic.ToolUse{ID: "next", Name: "write_file"}, Reply: make(chan bool, 1)}
	_, _ = m.Update(approvalMsg{request: queued})
	if m.pending != nil || len(m.approvalQueue) != 1 {
		t.Fatalf("pending=%v queued=%d; approval should wait behind execution viewer", m.pending, len(m.approvalQueue))
	}
	if item := m.findToolActivity("next"); item == nil || item.Status != ToolActivityAwaitingApproval {
		t.Fatalf("queued tool activity = %#v; want awaiting approval", item)
	}

	m.finishExecution("running", ToolActivityCompleted, "")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.pending == nil || m.pending.Call.ID != "next" || len(m.approvalQueue) != 0 {
		t.Fatalf("after dismiss pending=%#v queued=%d; want next approval activated", m.pending, len(m.approvalQueue))
	}
}
