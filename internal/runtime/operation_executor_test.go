package runtime

import (
	"context"
	"errors"
	"testing"

	agentic "github.com/regularkevvv/agentic"

	"github.com/ubpat16/coder/internal/engine"
)

type fakeAgentRuntime struct {
	stream       *agentic.StreamResult
	runErr       error
	uncertain    []string
	recoverErr   error
	runCalls     int
	recoverCalls int
}

func (f *fakeAgentRuntime) RunStream(context.Context, string, string, []agentic.Message) (*agentic.StreamResult, []string, error) {
	f.runCalls++
	return f.stream, append([]string(nil), f.uncertain...), f.runErr
}

func (f *fakeAgentRuntime) RecoverSession(context.Context, string, []agentic.Message) ([]agentic.Message, []string, error) {
	f.recoverCalls++
	return nil, append([]string(nil), f.uncertain...), f.recoverErr
}

func makeAgentStream(events ...agentic.StreamEvent) *agentic.StreamResult {
	ch := make(chan agentic.StreamEvent, len(events))
	for _, event := range events {
		ch <- event
	}
	close(ch)
	stream := agentic.NewStreamResult(ch)
	stream.SetSnapshot(agentic.ExecutionSnapshot{Status: agentic.ExecutionCompleted})
	return stream
}

func TestAgentOperationExecutorMapsStreamEvents(t *testing.T) {
	stream := makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "Hello "},
		agentic.StreamEvent{Type: agentic.StreamEventThinkingDelta, Delta: "Checking the project"},
		agentic.StreamEvent{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-1", Name: "read_file"}},
		agentic.StreamEvent{Type: agentic.StreamEventToolResult, ToolCallID: "call-1"},
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "world"},
	)
	agent := &fakeAgentRuntime{stream: stream, uncertain: []string{"run_command"}}
	executor := agentOperationExecutor{agent: agent}
	var events []engine.Event
	result, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_1", SessionID: "0123456789abcdef01234567",
	}, "prompt", func(event engine.Event) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}
	if result.FinalMessage != "Hello world" {
		t.Fatalf("FinalMessage = %q, want %q", result.FinalMessage, "Hello world")
	}
	if len(result.Warnings) != 1 || result.Warnings[0] != "run_command" {
		t.Fatalf("Warnings = %#v", result.Warnings)
	}
	if agent.runCalls != 1 {
		t.Fatalf("RunStream calls = %d, want 1", agent.runCalls)
	}
	wantTypes := []engine.EventType{
		engine.EventAssistantDelta,
		engine.EventThinkingDelta,
		engine.EventToolActivity,
		engine.EventToolActivity,
		engine.EventAssistantDelta,
	}
	if len(events) != len(wantTypes) {
		t.Fatalf("emitted %d events, want %d", len(events), len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Errorf("event[%d].Type = %q, want %q", i, events[i].Type, want)
		}
	}
	if events[0].Text == nil || events[0].Text.Channel != engine.TextChannelAssistant {
		t.Fatal("assistant text delta was not mapped to assistant channel")
	}
	if events[1].Text == nil || events[1].Text.Channel != engine.TextChannelThinking {
		t.Fatal("thinking delta was not mapped to thinking channel")
	}
	if events[2].Tool == nil || events[2].Tool.State != engine.ToolActivityStarted ||
		events[2].Tool.CallID != "call-1" || events[2].Tool.Name != "read_file" {
		t.Fatalf("tool start event = %#v", events[2].Tool)
	}
	if events[3].Tool == nil || events[3].Tool.State != engine.ToolActivityCompleted ||
		events[3].Tool.CallID != "call-1" {
		t.Fatalf("tool result event = %#v", events[3].Tool)
	}
}

func TestAgentOperationExecutorPropagatesStreamAndRunErrors(t *testing.T) {
	streamErr := errors.New("provider stream failed")
	agent := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "partial"},
		agentic.StreamEvent{Type: agentic.StreamEventError, Error: streamErr},
	)}
	executor := agentOperationExecutor{agent: agent}
	_, err := executor.ExecuteOperation(context.Background(), engine.Operation{SessionID: "0123456789abcdef01234567"}, "prompt", func(engine.Event) {})
	if !errors.Is(err, streamErr) {
		t.Fatalf("stream error = %v, want wrapped %v", err, streamErr)
	}

	runErr := errors.New("preflight failed")
	agent = &fakeAgentRuntime{runErr: runErr}
	executor = agentOperationExecutor{agent: agent}
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{SessionID: "0123456789abcdef01234567"}, "prompt", func(engine.Event) {})
	if !errors.Is(err, runErr) {
		t.Fatalf("RunStream error = %v, want %v", err, runErr)
	}
}

func TestAgentOperationExecutorRejectsInvalidStream(t *testing.T) {
	agent := &fakeAgentRuntime{stream: nil}
	executor := agentOperationExecutor{agent: agent}
	if _, err := executor.ExecuteOperation(context.Background(), engine.Operation{}, "prompt", func(engine.Event) {}); err == nil {
		t.Fatal("nil stream must be rejected")
	}
}

func TestAgentOperationReconcilerMapsOutcomes(t *testing.T) {
	tests := []struct {
		name        string
		uncertain   []string
		recoverErr  error
		wantState   engine.RecoveryState
		wantWarning bool
	}{
		{name: "clean", wantState: engine.RecoveryStateClean},
		{name: "recovered uncertain tools", uncertain: []string{"run_command"}, wantState: engine.RecoveryStateRecovered, wantWarning: true},
		{name: "unavailable recovery", recoverErr: errors.New("journal unavailable"), wantState: engine.RecoveryStateNeedsAttention, wantWarning: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			agent := &fakeAgentRuntime{uncertain: test.uncertain, recoverErr: test.recoverErr}
			reconciler := agentOperationReconciler{agent: agent}
			result, err := reconciler.ReconcileOperation(context.Background(), engine.Operation{
				ID: "op_1", SessionID: "0123456789abcdef01234567",
			})
			if err != nil {
				t.Fatalf("ReconcileOperation() error = %v", err)
			}
			if result.State != test.wantState {
				t.Fatalf("State = %q, want %q", result.State, test.wantState)
			}
			if test.wantWarning && len(result.Warnings) == 0 {
				t.Fatal("expected recovery warning")
			}
			if agent.recoverCalls != 1 {
				t.Fatalf("RecoverSession calls = %d, want 1", agent.recoverCalls)
			}
		})
	}
}

func TestAgentOperationReconcilerPropagatesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agent := &fakeAgentRuntime{recoverErr: context.Canceled}
	reconciler := agentOperationReconciler{agent: agent}
	_, err := reconciler.ReconcileOperation(ctx, engine.Operation{SessionID: "0123456789abcdef01234567"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ReconcileOperation() error = %v, want context cancellation", err)
	}
}

func TestAgentRuntimeHolderUsesCurrentEngineAfterModelSwitch(t *testing.T) {
	holder := &agentRuntimeHolder{}
	first := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "first"},
	)}
	second := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "second"},
	)}
	holder.Set(first)
	executor := agentOperationExecutor{agent: holder}

	firstResult, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		SessionID: "0123456789abcdef01234567",
	}, "prompt one", func(engine.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if firstResult.FinalMessage != "first" || first.runCalls != 1 {
		t.Fatalf("first engine result/calls = %q/%d", firstResult.FinalMessage, first.runCalls)
	}

	holder.Set(second)
	secondResult, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		SessionID: "0123456789abcdef01234567",
	}, "prompt two", func(engine.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if secondResult.FinalMessage != "second" || second.runCalls != 1 {
		t.Fatalf("second engine result/calls = %q/%d", secondResult.FinalMessage, second.runCalls)
	}
	if first.runCalls != 1 {
		t.Fatalf("old engine received %d calls after replacement", first.runCalls)
	}

	if _, _, err := holder.RecoverSession(context.Background(), "0123456789abcdef01234567", nil); err != nil {
		t.Fatal(err)
	}
	if second.recoverCalls != 1 || first.recoverCalls != 0 {
		t.Fatalf("recovery calls old/new = %d/%d, want 0/1", first.recoverCalls, second.recoverCalls)
	}
}
