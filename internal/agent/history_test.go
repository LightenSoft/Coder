package agent

import (
	"context"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"
)

func TestPreserveLatestUserTurnRestoresDroppedQueryAndCompleteToolPair(t *testing.T) {
	call := agentic.ToolUse{ID: "call-current", Name: "web_search", Input: map[string]any{"query": "latest docs"}}
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleSystem, "system"),
		agentic.NewTextMessage(agentic.RoleUser, "older request"),
		agentic.NewTextMessage(agentic.RoleAssistant, "older answer"),
		agentic.NewTextMessage(agentic.RoleUser, "Find the latest docs"),
		agentic.NewToolUseMessage(call),
		agentic.NewToolResultMessage(call.ID, "latest documentation", false),
	}

	// Simulate a sliding-window processor that lost the current user request
	// but retained the current tool-call/result suffix.
	base := agentic.HistoryProcessorFunc(func(_ context.Context, _ []agentic.Message) ([]agentic.Message, error) {
		return []agentic.Message{messages[0], messages[4], messages[5]}, nil
	})
	processor := preserveLatestUserTurn(base)
	got, err := processor.Process(context.Background(), messages)
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}

	latestUserIndex := -1
	callIndex, resultIndex := -1, -1
	for i, message := range got {
		if message.Role == agentic.RoleUser && message.GetTextContent() == "Find the latest docs" {
			latestUserIndex = i
		}
		if len(message.GetToolUses()) > 0 {
			callIndex = i
		}
		if message.Role == agentic.RoleTool && len(message.GetToolResults()) > 0 {
			resultIndex = i
		}
	}
	if latestUserIndex < 0 {
		t.Fatal("latest user query was removed by history processing")
	}
	if !(latestUserIndex < callIndex && callIndex < resultIndex) {
		t.Fatalf("latest turn order = user:%d call:%d result:%d; want user < call < result", latestUserIndex, callIndex, resultIndex)
	}
	if len(got) != 4 {
		t.Fatalf("processed messages = %d, want system + latest user + tool call + tool result", len(got))
	}
}

func TestPreserveLatestUserTurnDropsDanglingToolMessages(t *testing.T) {
	validCall := agentic.ToolUse{ID: "call-valid", Name: "read_file", Input: map[string]any{"path": "README.md"}}
	orphanCall := agentic.ToolUse{ID: "call-orphan", Name: "run_command", Input: map[string]any{"command": "pwd"}}
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Inspect the workspace"),
		agentic.NewToolUseMessage(validCall, orphanCall),
		agentic.NewToolResultMessage(validCall.ID, "README content", false),
		agentic.NewToolResultMessage("result-orphan", "orphan", false),
	}

	processor := preserveLatestUserTurn(nil)
	got, err := processor.Process(context.Background(), messages)
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}

	var calls, results []string
	for _, message := range got {
		for _, call := range message.GetToolUses() {
			calls = append(calls, call.ID)
		}
		for _, result := range message.GetToolResults() {
			results = append(results, result.ToolUseID)
		}
	}
	if len(calls) != 1 || calls[0] != validCall.ID {
		t.Fatalf("tool calls = %v, want only %q", calls, validCall.ID)
	}
	if len(results) != 1 || results[0] != validCall.ID {
		t.Fatalf("tool results = %v, want only %q", results, validCall.ID)
	}
}

func TestPreserveLatestUserTurnDoesNotMutateOriginalMessages(t *testing.T) {
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "Keep this request"),
		agentic.NewToolUseMessage(agentic.ToolUse{ID: "call-1", Name: "list_files"}),
	}
	originalText := messages[0].GetTextContent()
	processor := preserveLatestUserTurn(nil)
	_, err := processor.Process(context.Background(), messages)
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if messages[0].GetTextContent() != originalText || !strings.Contains(messages[1].GetToolUses()[0].ID, "call-1") {
		t.Fatal("history processor mutated the caller's original messages")
	}
}
