package agent

import (
	"context"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"
)

type completionResponseModel struct {
	response *agentic.ChatResponse
	stream   *agentic.StreamResult
	request  *agentic.ChatRequest
}

func (m *completionResponseModel) Name() string { return "completion-test-model" }

func (m *completionResponseModel) Request(_ context.Context, request *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.request = request
	return m.response, nil
}

func (m *completionResponseModel) RequestStream(_ context.Context, request *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.request = request
	return m.stream, nil
}

func TestValidateCompletionSignalRequiresExplicitFinishCall(t *testing.T) {
	ctx, state := withCompletionState(context.Background())

	if err := validateCompletionSignal(ctx, "Let me inspect the email package."); err == nil {
		t.Fatal("ordinary assistant narration must not complete a run")
	}

	state.markCompleted()
	if err := validateCompletionSignal(ctx, "The implementation is complete."); err != nil {
		t.Fatalf("explicitly completed run was rejected: %v", err)
	}
	if err := validateCompletionSignal(ctx, "  "); err == nil {
		t.Fatal("empty final output must be rejected")
	}
}

func TestPlanAwareModelAddsExplicitCompletionTool(t *testing.T) {
	inner := &completionResponseModel{response: &agentic.ChatResponse{}}
	model := &planAwareModel{inner: inner}
	request := &agentic.ChatRequest{
		Model:    "test-model",
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Do the work")},
	}

	if _, err := model.Request(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, tool := range inner.request.Tools {
		if tool.Function.Name == completionToolName {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("model tools do not include %q", completionToolName)
	}
	if len(request.Tools) != 0 {
		t.Fatalf("original request was mutated: %#v", request.Tools)
	}
	withTool := withCompletionTool(inner.request.Tools)
	if len(withTool) != len(inner.request.Tools) {
		t.Fatalf("completion tool was duplicated: before=%d after=%d", len(inner.request.Tools), len(withTool))
	}
}

func TestPlanAwareModelConvertsExplicitFinishToolToFinalText(t *testing.T) {
	ctx, state := withCompletionState(context.Background())
	inner := &completionResponseModel{response: &agentic.ChatResponse{
		Message: agentic.NewToolUseMessage(agentic.ToolUse{
			ID:   "finish-1",
			Name: completionToolName,
			Input: map[string]interface{}{
				"final_message": "The email package issue is fixed and verified.",
			},
		}),
	}}
	model := &planAwareModel{inner: inner}

	response, err := model.Request(ctx, &agentic.ChatRequest{
		Model:    "test-model",
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Fix the email package")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !state.isCompleted() {
		t.Fatal("valid coder_finish call did not mark the run complete")
	}
	if got := response.Message.GetTextContent(); got != "The email package issue is fixed and verified." {
		t.Fatalf("final assistant text = %q", got)
	}
	if calls := response.Message.GetToolUses(); len(calls) != 0 {
		t.Fatalf("internal completion tool leaked into Agentic: %#v", calls)
	}
	if err := validateCompletionSignal(ctx, response.Message.GetTextContent()); err != nil {
		t.Fatalf("explicit completion was rejected by the output validator: %v", err)
	}
}

func TestPlanAwareModelDoesNotCompleteOnOrdinaryText(t *testing.T) {
	ctx, state := withCompletionState(context.Background())
	inner := &completionResponseModel{response: &agentic.ChatResponse{
		Message: agentic.NewTextMessage(agentic.RoleAssistant, "Let me inspect the email package now."),
	}}
	model := &planAwareModel{inner: inner}

	response, err := model.Request(ctx, &agentic.ChatRequest{
		Model:    "test-model",
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Fix the email package")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if state.isCompleted() {
		t.Fatal("ordinary assistant text incorrectly marked the run complete")
	}
	if err := validateCompletionSignal(ctx, response.Message.GetTextContent()); err == nil {
		t.Fatal("ordinary assistant text passed the completion validator")
	}
}

func TestPlanAwareModelConvertsStreamingFinishToolToFinalText(t *testing.T) {
	ctx, state := withCompletionState(context.Background())
	events := make(chan agentic.StreamEvent, 3)
	events <- agentic.StreamEvent{
		Type:    agentic.StreamEventToolCallStart,
		ToolUse: &agentic.ToolUse{ID: "finish-stream-1", Name: completionToolName},
	}
	events <- agentic.StreamEvent{
		Type:       agentic.StreamEventToolCallDelta,
		ToolCallID: "finish-stream-1",
		Delta:      `{"final_message":"The task is complete."}`,
	}
	events <- agentic.StreamEvent{Type: agentic.StreamEventDone}
	close(events)

	inner := &completionResponseModel{stream: agentic.NewStreamResult(events)}
	model := &planAwareModel{inner: inner}
	stream, err := model.RequestStream(ctx, &agentic.ChatRequest{
		Model:    "test-model",
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Complete the task")},
	})
	if err != nil {
		t.Fatal(err)
	}

	var text strings.Builder
	var toolStarts int
	for event := range stream.Events {
		switch event.Type {
		case agentic.StreamEventTextDelta:
			text.WriteString(event.Delta)
		case agentic.StreamEventToolCallStart:
			toolStarts++
		}
	}
	if !state.isCompleted() {
		t.Fatal("streaming coder_finish call did not mark the run complete")
	}
	if text.String() != "The task is complete." {
		t.Fatalf("streamed final text = %q", text.String())
	}
	if toolStarts != 0 {
		t.Fatalf("internal finish tool leaked as %d visible tool calls", toolStarts)
	}
}

func TestPlanAwareModelKeepsOrdinaryStreamingTextNonTerminal(t *testing.T) {
	ctx, state := withCompletionState(context.Background())
	events := make(chan agentic.StreamEvent, 2)
	events <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "I will inspect the email package."}
	events <- agentic.StreamEvent{Type: agentic.StreamEventDone}
	close(events)

	inner := &completionResponseModel{stream: agentic.NewStreamResult(events)}
	model := &planAwareModel{inner: inner}
	stream, err := model.RequestStream(ctx, &agentic.ChatRequest{
		Model:    "test-model",
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "Fix the email package")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Text(); err != nil {
		t.Fatal(err)
	}
	if state.isCompleted() {
		t.Fatal("ordinary streaming narration incorrectly marked the run complete")
	}
	if err := validateCompletionSignal(ctx, "I will inspect the email package."); err == nil {
		t.Fatal("ordinary streaming narration passed the completion validator")
	}
}

type scriptedCompletionModel struct {
	responses []*agentic.ChatResponse
	calls     int
}

func (m *scriptedCompletionModel) Name() string { return "scripted-completion-model" }

func (m *scriptedCompletionModel) Request(_ context.Context, _ *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	if m.calls >= len(m.responses) {
		return nil, context.DeadlineExceeded
	}
	response := m.responses[m.calls]
	m.calls++
	return response, nil
}

func TestAgentRunContinuesAfterNarrationUntilExplicitFinishSignal(t *testing.T) {
	ctx, _ := withCompletionState(context.Background())
	inner := &scriptedCompletionModel{responses: []*agentic.ChatResponse{
		{Message: agentic.NewTextMessage(agentic.RoleAssistant, "Let me inspect the email package first.")},
		{Message: agentic.NewToolUseMessage(agentic.ToolUse{
			ID:   "finish-2",
			Name: completionToolName,
			Input: map[string]interface{}{
				"final_message": "The email package issue is fixed and verified.",
			},
		})},
	}}
	model := &planAwareModel{inner: inner}
	runner := agentic.NewAgent("Complete the requested work.", model,
		agentic.WithMaxIterations(4),
		agentic.WithOutputValidatorFunc(validateCompletionSignal),
	)

	result, err := runner.Run(ctx, "Fix the email package")
	if err != nil {
		t.Fatalf("run failed before explicit completion: %v", err)
	}
	if inner.calls != 2 {
		t.Fatalf("model calls = %d, want narration retry followed by explicit finish", inner.calls)
	}
	if result.Output != "The email package issue is fixed and verified." {
		t.Fatalf("run output = %q", result.Output)
	}
}

func TestCompletionToolDoesNotSuppressRegularToolCalls(t *testing.T) {
	ctx, state := withCompletionState(context.Background())
	events := make(chan agentic.StreamEvent, 4)
	events <- agentic.StreamEvent{
		Type:    agentic.StreamEventToolCallStart,
		ToolUse: &agentic.ToolUse{ID: "finish-mixed", Name: completionToolName},
	}
	events <- agentic.StreamEvent{
		Type:    agentic.StreamEventToolCallStart,
		ToolUse: &agentic.ToolUse{ID: "shell-1", Name: "run_command"},
	}
	events <- agentic.StreamEvent{
		Type:       agentic.StreamEventToolCallDelta,
		ToolCallID: "shell-1",
		Delta:      `{"command":"go test ./..."}`,
	}
	events <- agentic.StreamEvent{Type: agentic.StreamEventDone}
	close(events)

	stream := applyCompletionStream(ctx, agentic.NewStreamResult(events))
	var toolNames []string
	var unexpectedText string
	for event := range stream.Events {
		if event.Type == agentic.StreamEventToolCallStart && event.ToolUse != nil {
			toolNames = append(toolNames, event.ToolUse.Name)
		}
		if event.Type == agentic.StreamEventTextDelta {
			unexpectedText += event.Delta
		}
	}
	if len(toolNames) != 1 || toolNames[0] != "run_command" {
		t.Fatalf("forwarded tool calls = %#v, want only run_command", toolNames)
	}
	if unexpectedText != "" {
		t.Fatalf("mixed completion/tool response injected unexpected text: %q", unexpectedText)
	}
	if state.isCompleted() {
		t.Fatal("coder_finish mixed with another tool incorrectly completed the run")
	}
}
