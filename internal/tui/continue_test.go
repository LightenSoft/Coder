package tui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

type continueTestEngine struct {
	recoverCalls               int
	recovered                  []agentic.Message
	closed                     []string
	closeErr                   error
	recoveredConversationIDs   []string
	recoveredLogicalSessionIDs []string
}

func (e *continueTestEngine) RunStream(context.Context, string, string, []agentic.Message) (*agentic.StreamResult, []string, error) {
	return nil, nil, nil
}

func (e *continueTestEngine) RecoverSession(ctx context.Context, conversationID string, _ []agentic.Message) ([]agentic.Message, []string, error) {
	e.recoverCalls++
	e.recoveredConversationIDs = append(e.recoveredConversationIDs, conversationID)
	if logicalSessionID, ok := session.IDFromContext(ctx); ok {
		e.recoveredLogicalSessionIDs = append(e.recoveredLogicalSessionIDs, logicalSessionID)
	}
	return append([]agentic.Message(nil), e.recovered...), nil, nil
}

func (e *continueTestEngine) CloseSession(_ context.Context, id string) error {
	e.closed = append(e.closed, id)
	return e.closeErr
}

func TestContinueRecoversCurrentCheckpointThenSubmitsContinuation(t *testing.T) {
	baseDir := t.TempDir()
	store, err := session.NewStore(baseDir, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Implement feature X"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "assistant", Content: "I inspected the project.", Status: "partial"}); err != nil {
		t.Fatal(err)
	}

	// Reopening the store simulates a process restart after the partial turn.
	store, err = session.NewStore(baseDir, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	active, found, err := store.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !found || active.ID != id {
		t.Fatalf("reopened active session = %#v, found=%t; want %q", active, found, id)
	}

	recovered := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Implement feature X"),
		agentic.NewTextMessage(agentic.RoleAssistant, "I inspected the project."),
	}
	engine := &continueTestEngine{recovered: recovered}
	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: id, Engine: engine})

	cmd := m.handleCommand("/continue")
	if cmd == nil {
		t.Fatal("/continue returned no recovery command")
	}
	if !m.recovering {
		t.Fatal("/continue did not mark checkpoint recovery as active")
	}

	result := cmd()
	recoveredModel, continuationCmd := m.Update(result)
	if recoveredModel != m {
		t.Fatal("recovery unexpectedly replaced the TUI model")
	}
	if engine.recoverCalls != 1 {
		t.Fatalf("recovery calls = %d, want 1", engine.recoverCalls)
	}
	if len(engine.recoveredConversationIDs) != 1 || engine.recoveredConversationIDs[0] != id {
		t.Fatalf("recovered Agentic conversation IDs = %#v, want [%q]", engine.recoveredConversationIDs, id)
	}
	if len(engine.recoveredLogicalSessionIDs) != 1 || engine.recoveredLogicalSessionIDs[0] != id {
		t.Fatalf("recovery logical session IDs = %#v, want [%q]", engine.recoveredLogicalSessionIDs, id)
	}
	if continuationCmd == nil {
		t.Fatal("successful /continue recovery did not schedule a continuation turn")
	}
	if !m.busy || m.recovering {
		t.Fatalf("after recovery: busy=%t recovering=%t, want busy continuation", m.busy, m.recovering)
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	lastUser := ""
	for _, record := range transcript.Records {
		if record.Type == "user" {
			lastUser = record.Content
		}
	}
	if !strings.Contains(lastUser, "Continue the active task from durable state") {
		t.Fatalf("last persisted user message = %q, want continuation instruction", lastUser)
	}
}

func TestContinueRequiresAnExistingTask(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	engine := &continueTestEngine{}
	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: id, Engine: engine})

	cmd := m.handleCommand("/continue")
	if cmd != nil {
		t.Fatal("/continue should not start recovery when the session has no prior task")
	}
	if engine.recoverCalls != 0 || m.recovering || m.busy {
		t.Fatalf("empty session triggered work: calls=%d recovering=%t busy=%t", engine.recoverCalls, m.recovering, m.busy)
	}
	if !strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), "no previous task") {
		t.Fatal("empty-session explanation was not shown")
	}
}

func TestContinueCommandIsRejectedWhileTurnIsBusy(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.busy = true
	if cmd := m.handleCommand("/continue"); cmd != nil {
		t.Fatal("/continue should be rejected while a turn is active")
	}
	if !strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), "Cannot continue while a turn") {
		t.Fatal("busy-session explanation was not shown")
	}
}

func TestResumeCommandDoesNotStartContinuationPrompt(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Old task"}); err != nil {
		t.Fatal(err)
	}
	engine := &continueTestEngine{recovered: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Old task")}}
	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: "0123456789abcdef01234567", Engine: engine})

	cmd := m.handleCommand("/resume " + id)
	if cmd == nil {
		t.Fatal("/resume returned no recovery command")
	}
	result := cmd()
	_, next := m.Update(result)
	if next != nil || m.busy {
		t.Fatal("/resume should restore the checkpoint without submitting a new continuation prompt")
	}
}

var _ ChatEngine = (*continueTestEngine)(nil)
var _ SessionRecoverer = (*continueTestEngine)(nil)
var _ SessionCloser = (*continueTestEngine)(nil)

func TestContinueCarriesForwardTranscriptRequestMissingFromModelCheckpoint(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Fix the crash recovery bug"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "assistant", Content: "I inspected the failing code before the crash.", Status: "partial"}); err != nil {
		t.Fatal(err)
	}

	m := New(Options{
		Workspace: "/workspace/project",
		Sessions:  store,
		SessionID: id,
		Engine:    &continueTestEngine{},
	})
	prompt := m.continuationPrompt()
	if !strings.Contains(prompt, "Fix the crash recovery bug") {
		t.Fatalf("continuation prompt omitted the latest durable user request: %q", prompt)
	}
	if !strings.Contains(prompt, "I inspected the failing code before the crash") {
		t.Fatalf("continuation prompt omitted the partial assistant context: %q", prompt)
	}
}

func TestContinueDoesNotDuplicateTaskAlreadyPresentInRecoveredHistory(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Implement feature Y"}); err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: id})
	m.historyCache = []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Implement feature Y")}
	prompt := m.continuationPrompt()
	if strings.Contains(prompt, "Original user request (JSON-encoded)") {
		t.Fatalf("continuation duplicated a request already in model history: %q", prompt)
	}
}

func TestSessionsCommandShowsNumberedTitlesAndCurrentState(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	savedID, err := store.New("first-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(savedID, session.Record{Type: "user", Content: "Repair the command output viewer"}); err != nil {
		t.Fatal(err)
	}
	currentID, err := store.New("second-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(currentID, session.Record{Type: "user", Content: "Add numbered session restoration"}); err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: currentID})
	m.handleCommand("/sessions")
	output := ansi.Strip(strings.Join(m.log, "\n"))
	if !strings.Contains(output, "1. Add numbered session restoration") || !strings.Contains(output, "current") {
		t.Fatalf("newest/current session was not listed with its title: %s", output)
	}
	if !strings.Contains(output, "2. Repair the command output viewer") || !strings.Contains(output, "saved") {
		t.Fatalf("older/saved session was not listed with its title: %s", output)
	}
	if len(m.sessionChoices) != 2 || m.sessionChoices[0] != currentID || m.sessionChoices[1] != savedID {
		t.Fatalf("session choices = %#v, want newest-first IDs [%q %q]", m.sessionChoices, currentID, savedID)
	}
}

func TestBareSessionNumberRestoresTheDisplayedSession(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	olderID, err := store.New("older-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(olderID, session.Record{Type: "user", Content: "Older saved conversation"}); err != nil {
		t.Fatal(err)
	}
	currentID, err := store.New("current-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(currentID, session.Record{Type: "user", Content: "Current conversation"}); err != nil {
		t.Fatal(err)
	}

	engine := &continueTestEngine{}
	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: currentID, Engine: engine})
	m.handleCommand("/sessions")
	m.input.SetValue("2")
	updated, cmd := m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
	if updated != m {
		t.Fatal("numeric session selection unexpectedly replaced the TUI model")
	}
	if m.sessionID != olderID {
		t.Fatalf("selected session = %q, want older session %q", m.sessionID, olderID)
	}
	if cmd == nil || !m.recovering {
		t.Fatal("numeric session selection did not start session recovery")
	}
	if len(m.sessionChoices) != 0 {
		t.Fatalf("session picker was not cleared after selection: %#v", m.sessionChoices)
	}
}

func TestResumeAcceptsNumericSessionSelectorWithoutOpeningPicker(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	olderID, err := store.New("older-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(olderID, session.Record{Type: "user", Content: "Older saved conversation"}); err != nil {
		t.Fatal(err)
	}
	currentID, err := store.New("current-model")
	if err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: currentID, Engine: &continueTestEngine{}})
	cmd := m.handleCommand("/resume 2")
	if cmd == nil {
		t.Fatal("/resume 2 did not start recovery")
	}
	if m.sessionID != olderID {
		t.Fatalf("resumed session = %q, want older session %q", m.sessionID, olderID)
	}
}

func TestContinueCanResumeAnActivePlanWithoutConversationHistory(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreatePlan(id, session.Plan{
		Title: "Implement authentication", Objective: "Build authentication and session recovery",
		Tasks: []session.PlanTask{{ID: "task-001", Title: "Implement recovery"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	conversationID, err := store.ResetConversation(id)
	if err != nil {
		t.Fatal(err)
	}
	engine := &continueTestEngine{}
	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: id, Engine: engine})

	cmd := m.handleCommand("/continue")
	if cmd == nil || !m.recovering {
		t.Fatal("/continue did not start recovery for an active plan")
	}
	_, continuationCmd := m.Update(cmd())
	if len(engine.recoveredConversationIDs) != 1 || engine.recoveredConversationIDs[0] != conversationID {
		t.Fatalf("recovery conversation IDs = %#v, want [%q]", engine.recoveredConversationIDs, conversationID)
	}
	if len(engine.recoveredLogicalSessionIDs) != 1 || engine.recoveredLogicalSessionIDs[0] != id {
		t.Fatalf("recovery logical session IDs = %#v, want [%q]", engine.recoveredLogicalSessionIDs, id)
	}
	if continuationCmd == nil || !m.busy {
		t.Fatal("recovered active plan did not schedule a continuation")
	}
	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	lastUser := ""
	for _, record := range transcript.Records {
		if record.Type == "user" {
			lastUser = record.Content
		}
	}
	if !strings.Contains(lastUser, "A durable implementation plan is active") || !strings.Contains(lastUser, "plan_get") {
		t.Fatalf("continuation prompt omitted plan recovery instruction: %q", lastUser)
	}
}
