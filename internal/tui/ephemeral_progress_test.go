package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

func newProgressTestModel(t *testing.T) (*Model, *session.Store, string) {
	t.Helper()

	store, err := session.NewStore(t.TempDir(), "/workspace/progress-test")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Workspace: "/workspace/progress-test",
		Sessions:  store,
		SessionID: id,
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	return m, store, id
}

func TestThinkingDeltaIsVisibleButNotPersistedInDisplayTranscript(t *testing.T) {
	m, store, id := newProgressTestModel(t)
	const thought = "I should inspect the official SDK documentation first."

	m.handleStreamEvent(agentic.StreamEvent{
		Type:  agentic.StreamEventThinkingDelta,
		Delta: thought,
	})
	if !strings.Contains(ansi.Strip(m.conversationContent()), thought) {
		t.Fatal("thinking delta was not rendered in the live conversation")
	}

	m.finishTurn()
	if !strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), thought) {
		t.Fatal("thinking delta was not retained in the current TUI session")
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range transcript.Records {
		if strings.Contains(record.Content, thought) {
			t.Fatalf("thinking delta was persisted as a visible %s transcript record", record.Type)
		}
	}

	resumed := New(Options{Workspace: "/workspace/progress-test", Sessions: store, SessionID: id})
	if err := resumed.restoreSession(id); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ansi.Strip(strings.Join(resumed.log, "\n")), thought) {
		t.Fatal("transient thinking delta was restored as chat history")
	}
}

func TestToolCallNarrationIsVisibleButOnlyFinalAnswerIsPersisted(t *testing.T) {
	m, store, id := newProgressTestModel(t)
	const narration = "I'll search for the DiceBear Python SDK."
	const thought = "I should compare the package documentation with its repository."
	const answer = "The SDK supports generating customizable avatars."

	toolUse := agentic.ToolUse{ID: "call-search-1", Name: "web_search", Input: map[string]any{"query": "DiceBear Python SDK"}}
	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: narration})
	if !strings.Contains(ansi.Strip(m.conversationContent()), narration) {
		t.Fatal("assistant narration was not shown while streaming")
	}
	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventThinkingDelta, Delta: thought})
	m.handleStreamEvent(agentic.StreamEvent{
		Type:    agentic.StreamEventToolCallStart,
		ToolUse: &toolUse,
	})

	// Model protocol history may contain narration and thinking parts that
	// must be filtered before persistence, while tool protocol entries stay.
	protocolMessages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Research DiceBear Python SDK"),
		agentic.NewTextMessage(agentic.RoleAssistant, narration),
		{
			Role: agentic.RoleAssistant,
			Content: []agentic.Part{
				{Type: agentic.ContentText, Text: narration},
				{Type: agentic.ContentThinking, Thinking: &agentic.ThinkingBlock{Text: thought, ProviderName: "openai"}},
				{Type: agentic.ContentToolUse, ToolUse: &toolUse},
			},
		},
		agentic.NewToolResultMessage(toolUse.ID, "Found the DiceBear SDK repository", false),
		agentic.NewTextMessage(agentic.RoleAssistant, answer),
	}
	stream := agentic.NewStreamResult(make(chan agentic.StreamEvent))
	stream.SetSnapshot(agentic.ExecutionSnapshot{Messages: protocolMessages})
	m.stream = stream
	if m.streaming.Len() != 0 {
		t.Fatal("pre-tool narration remained in the final-answer stream buffer")
	}
	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: answer})
	m.finishTurn()

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 1 || transcript.Records[0].Type != "assistant" {
		t.Fatalf("visible transcript records = %#v, want only one final assistant message", transcript.Records)
	}
	if transcript.Records[0].Content != answer {
		t.Fatalf("persisted assistant content = %q, want final answer %q", transcript.Records[0].Content, answer)
	}

	historyData, err := store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	history, err := agentic.LoadHistory(historyData)
	if err != nil {
		t.Fatal(err)
	}
	var hasToolUse, hasToolResult, hasFinalAnswer bool
	for _, message := range history.Messages {
		if len(message.GetToolUses()) > 0 {
			hasToolUse = true
		}
		if message.Role == agentic.RoleTool {
			for _, result := range message.GetToolResults() {
				if result.Content == "Found the DiceBear SDK repository" {
					hasToolResult = true
				}
			}
		}
		if message.Role == agentic.RoleAssistant && message.GetTextContent() == answer {
			hasFinalAnswer = true
		}
		if strings.Contains(message.GetTextContent(), narration) || strings.Contains(message.GetThinkingContent(), thought) {
			t.Fatal("ephemeral narration or unsigned thinking leaked into saved Agentic history")
		}
	}
	if !hasToolUse || !hasToolResult || !hasFinalAnswer {
		t.Fatalf("saved Agentic history lost required protocol content: toolUse=%v toolResult=%v finalAnswer=%v", hasToolUse, hasToolResult, hasFinalAnswer)
	}
	for _, transient := range []string{narration, thought} {
		if strings.Contains(transcript.Records[0].Content, transient) {
			t.Fatalf("transient content %q leaked into final transcript", transient)
		}
		if !strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), transient) {
			t.Fatalf("transient content %q disappeared from the active UI", transient)
		}
	}
	if !strings.Contains(ansi.Strip(strings.Join(m.log, "\n")), answer) {
		t.Fatal("final answer is missing from the visible conversation")
	}

	resumed := New(Options{Workspace: "/workspace/progress-test", Sessions: store, SessionID: id})
	if err := resumed.restoreSession(id); err != nil {
		t.Fatal(err)
	}
	restored := ansi.Strip(strings.Join(resumed.log, "\n"))
	if !strings.Contains(restored, answer) {
		t.Fatal("resumed session is missing the final assistant answer")
	}
	if strings.Contains(restored, narration) || strings.Contains(restored, thought) {
		t.Fatal("resumed session contains ephemeral narration or thinking")
	}
}

func TestAssistantResponseWithoutToolCallsIsPersistedNormally(t *testing.T) {
	m, store, id := newProgressTestModel(t)
	const answer = "Here is the completed explanation."

	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: answer})
	m.finishTurn()

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 1 || transcript.Records[0].Content != answer {
		t.Fatalf("transcript = %#v, want the complete assistant response", transcript.Records)
	}
}

func TestProviderThinkingProtocolRemainsInAgenticHistory(t *testing.T) {
	m, store, id := newProgressTestModel(t)
	protocolMessages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Continue the avatar SDK research"),
		{
			Role: agentic.RoleAssistant,
			Content: []agentic.Part{{
				Type: agentic.ContentThinking,
				Thinking: &agentic.ThinkingBlock{
					Text:         "provider-managed context",
					Signature:    "provider-signature",
					ProviderName: "anthropic",
				},
			}},
		},
	}
	stream := agentic.NewStreamResult(make(chan agentic.StreamEvent))
	stream.SetSnapshot(agentic.ExecutionSnapshot{Messages: protocolMessages})
	m.stream = stream

	m.finishTurn()

	data, err := store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("Agentic model protocol history was not persisted")
	}
	history, err := agentic.LoadHistory(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Messages) != 2 || history.Messages[1].GetThinkingContent() != "provider-managed context" {
		t.Fatalf("provider thinking context was not preserved in Agentic history: %#v", history.Messages)
	}
	if !strings.Contains(string(data), "provider-signature") {
		t.Fatal("provider thinking signature was dropped from replayable Agentic history")
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range transcript.Records {
		if strings.Contains(record.Content, "provider-managed context") || strings.Contains(record.Content, "provider-signature") {
			t.Fatal("provider thinking protocol leaked into the visible transcript")
		}
	}
}

func TestSanitizeTransientAssistantNarrationKeepsToolProtocolAndFinalAnswer(t *testing.T) {
	toolUse := agentic.ToolUse{ID: "call-1", Name: "web_search"}
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Research the SDK"),
		agentic.NewTextMessage(agentic.RoleAssistant, "I'll search for the SDK first."),
		{
			Role: agentic.RoleAssistant,
			Content: []agentic.Part{
				{Type: agentic.ContentText, Text: "Let me check the repository."},
				{Type: agentic.ContentThinking, Thinking: &agentic.ThinkingBlock{Text: "provider thought", Signature: "signed-block", ProviderName: "anthropic"}},
				{Type: agentic.ContentToolUse, ToolUse: &toolUse},
			},
		},
		agentic.NewToolResultMessage("call-1", "search results", false),
		agentic.NewTextMessage(agentic.RoleAssistant, "Here is the SDK overview."),
	}

	filtered := sanitizeTransientAssistantContent(messages)
	if len(filtered) != 4 {
		t.Fatalf("filtered message count = %d, want 4: %#v", len(filtered), filtered)
	}
	if filtered[1].Role != agentic.RoleAssistant || len(filtered[1].GetToolUses()) != 1 {
		t.Fatal("tool-use protocol message was not preserved")
	}
	if filtered[1].GetTextContent() != "" {
		t.Fatalf("tool narration text = %q, want it removed from persisted model context", filtered[1].GetTextContent())
	}
	if filtered[1].GetThinkingContent() != "provider thought" {
		t.Fatal("provider-managed signed thinking block was not retained for protocol replay")
	}
	toolResults := filtered[2].GetToolResults()
	if filtered[2].Role != agentic.RoleTool || len(toolResults) != 1 || toolResults[0].Content != "search results" {
		t.Fatalf("tool result protocol message was not preserved: %#v", toolResults)
	}
	if filtered[3].GetTextContent() != "Here is the SDK overview." {
		t.Fatalf("final assistant response = %q, want it preserved", filtered[3].GetTextContent())
	}
	for _, message := range filtered {
		if strings.Contains(message.GetTextContent(), "I'll search") || strings.Contains(message.GetTextContent(), "Let me check") {
			t.Fatal("transient assistant narration leaked into persisted model context")
		}
	}
}

func TestUnsignedThinkingIsRemovedFromPersistedAgenticHistory(t *testing.T) {
	m, store, id := newProgressTestModel(t)
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Research the SDK"),
		{
			Role: agentic.RoleAssistant,
			Content: []agentic.Part{{
				Type:     agentic.ContentThinking,
				Thinking: &agentic.ThinkingBlock{Text: "transient unsigned thought", ProviderName: "openai"},
			}},
		},
	}
	stream := agentic.NewStreamResult(make(chan agentic.StreamEvent))
	stream.SetSnapshot(agentic.ExecutionSnapshot{Messages: messages})
	m.stream = stream

	m.finishTurn()

	data, err := store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	history, err := agentic.LoadHistory(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, message := range history.Messages {
		if strings.Contains(message.GetThinkingContent(), "transient unsigned thought") {
			t.Fatal("unsigned thinking content was persisted in Agentic history")
		}
	}
}

func TestThinkingAndNarrationBlocksPreserveStreamOrder(t *testing.T) {
	m, _, _ := newProgressTestModel(t)
	const narration = "First I'll locate the package repository."
	const thought = "I should compare its documented API with the source code."

	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: narration})
	m.handleStreamEvent(agentic.StreamEvent{Type: agentic.StreamEventThinkingDelta, Delta: thought})
	m.handleStreamEvent(agentic.StreamEvent{
		Type:    agentic.StreamEventToolCallStart,
		ToolUse: &agentic.ToolUse{ID: "call-order", Name: "web_search"},
	})

	visible := ansi.Strip(strings.Join(m.log, "\n"))
	narrationIndex := strings.Index(visible, narration)
	thinkingIndex := strings.Index(visible, thought)
	if narrationIndex < 0 || thinkingIndex < 0 {
		t.Fatalf("expected both transient blocks in visible log, got %q", visible)
	}
	if narrationIndex >= thinkingIndex {
		t.Fatalf("transient blocks were reordered: narration index=%d thinking index=%d", narrationIndex, thinkingIndex)
	}
}

func TestFinishTurnReleasesExecutionViewerWhenCompletionEventWasLost(t *testing.T) {
	m := New(Options{Workspace: "/workspace/project"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 32})
	m.started = time.Now()
	m.execution = &executionSession{
		callID: "call-orphaned", name: "run_command",
		status: ToolActivityRunning, startedAt: time.Now(),
	}

	m.finishTurn()
	if m.execution == nil || m.execution.status != ToolActivityFinished {
		t.Fatalf("execution after finishTurn = %#v, want finished with unconfirmed status", m.execution)
	}
	if view := m.executionView(); !plainContains(view, "status unconfirmed") || !plainContains(view, "completion event") {
		t.Fatalf("orphaned execution viewer does not explain missing completion event:\n%s", view)
	}
}
