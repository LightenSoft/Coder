package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

func TestRestoreSessionLoadsVisibleConversationAndExcludesToolActivity(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}

	records := []session.Record{
		{Type: "user", Content: "Inspect the project"},
		{Type: "assistant", Content: "I inspected the project and found the entry point."},
		{Type: "tool_activity", Content: "run_command: go test ./..."},
		{Type: "user", Content: "Now implement the fix"},
		{Type: "assistant", Content: "The fix is implemented.", Status: "complete"},
	}
	for _, record := range records {
		if err := store.Append(id, record); err != nil {
			t.Fatal(err)
		}
	}
	protocolMessages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Inspect the project"),
		agentic.NewToolUseMessage(agentic.ToolUse{ID: "call-1", Name: "read_file", Input: map[string]any{"path": "internal/app.go"}}),
		agentic.NewToolResultMessage("call-1", "source code", false),
		agentic.NewTextMessage(agentic.RoleAssistant, "I inspected the project."),
	}
	protocolHistory, err := agentic.NewHistory(protocolMessages...).SaveJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(id, protocolHistory); err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: "new-session"})
	if err := m.restoreSession(id); err != nil {
		t.Fatalf("restore session: %v", err)
	}

	transcript := ansi.Strip(strings.Join(m.log, "\n"))
	for _, expected := range []string{"Inspect the project", "I inspected the project", "Now implement the fix", "The fix is implemented", "Resumed session"} {
		if !strings.Contains(transcript, expected) {
			t.Errorf("restored transcript missing %q: %s", expected, transcript)
		}
	}
	if strings.Contains(transcript, "run_command") || strings.Contains(transcript, "go test ./...") {
		t.Fatalf("tool activity leaked into restored conversation: %s", transcript)
	}
	if len(m.historyCache) != len(protocolMessages) {
		t.Fatalf("model protocol history = %d messages, want %d; tool protocol messages must remain available to the LLM", len(m.historyCache), len(protocolMessages))
	}
	if m.sessionID != id {
		t.Fatalf("active session = %q, want %q", m.sessionID, id)
	}
}

func TestRestoreSessionDoesNotTreatActivityAsChatHistory(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "tool_activity", Content: "read_file"}); err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store})
	if err := m.restoreSession(id); err != nil {
		t.Fatalf("restore session: %v", err)
	}
	if strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), "read_file") {
		t.Fatal("restored tool activity as a chat message")
	}
}

func TestRestoreLegacyTranscriptUsesAgenticHistoryWithoutToolProtocol(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	history := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Legacy user message"),
		agentic.NewTextMessage(agentic.RoleAssistant, "Legacy assistant response"),
		agentic.NewToolUseMessage(agentic.ToolUse{ID: "call-1", Name: "read_file", Input: map[string]any{"path": "secret.go"}}),
		agentic.NewToolResultMessage("call-1", "private tool result", false),
	}
	lines := m.restoreTranscriptLines(session.Transcript{
		Version: 0,
		Records: []session.Record{{Type: "user", Content: "Legacy user message"}},
	}, history)
	transcript := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(transcript, "Legacy user message") || !strings.Contains(transcript, "Legacy assistant response") {
		t.Fatalf("legacy transcript was not reconstructed: %s", transcript)
	}
	if strings.Contains(transcript, "read_file") || strings.Contains(transcript, "private tool result") {
		t.Fatalf("Agentic tool protocol leaked into visible chat transcript: %s", transcript)
	}
}

func TestFailedTurnDoesNotExposeHistorySnapshotForPersistence(t *testing.T) {
	previous := []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "last successful prompt")}
	m := &Model{turnFailed: true, historyCache: previous}

	messages, ok := m.successfulHistorySnapshot()
	if ok {
		t.Fatal("failed turn returned a snapshot eligible for persistence")
	}
	if messages != nil {
		t.Fatalf("failed turn snapshot = %#v, want nil", messages)
	}
	if len(m.historyCache) != 1 || m.historyCache[0].GetTextContent() != "last successful prompt" {
		t.Fatal("failed turn replaced the last known-good in-memory history")
	}
}

func TestApplyRecoveredHistoryBackfillsInterruptedAssistantTranscriptOnce(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Implement the fix"}); err != nil {
		t.Fatal(err)
	}

	m := New(Options{Workspace: "/workspace/project", Sessions: store, SessionID: id})
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Implement the fix"),
		agentic.NewToolUseMessage(agentic.ToolUse{ID: "call-1", Name: "write_file"}),
		agentic.NewToolResultMessage("call-1", "file updated", false),
		agentic.NewTextMessage(agentic.RoleAssistant, "The fix is implemented and verified."),
	}

	m.applyRecoveredHistory(messages)
	m.applyRecoveredHistory(messages)

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 2 {
		t.Fatalf("display transcript has %d records, want user plus one recovered assistant", len(transcript.Records))
	}
	if transcript.Records[1].Type != "assistant" || transcript.Records[1].Content != "The fix is implemented and verified." {
		t.Fatalf("recovered assistant record = %#v", transcript.Records[1])
	}
	if len(m.historyCache) != len(messages) {
		t.Fatalf("recovered history cache has %d messages, want %d", len(m.historyCache), len(messages))
	}
}
