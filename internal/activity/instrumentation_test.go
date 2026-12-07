package activity

import (
	"context"
	"errors"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"

	"github.com/ubpat16/coder/internal/session"
)

var _ agentic.Instrumentation = (*Instrumentation)(nil)

func TestInstrumentationPublishesToolLifecycleWithoutMutatingCall(t *testing.T) {
	broker := NewBroker()
	instrumentation := NewInstrumentation(broker)
	call := agentic.ToolUse{
		ID:   "call-123",
		Name: "read_file",
		Input: map[string]any{
			"path":    "internal/app.go",
			"api_key": "must-not-be-visible",
		},
	}

	ctx, span := instrumentation.StartTool(context.Background(), agentic.ToolOperation{
		Call: call, Attempt: 2,
	})
	if ctx == nil || span == nil {
		t.Fatal("StartTool should return a call-scoped context and lifecycle span")
	}
	if got := CallIDFromContext(ctx); got != call.ID {
		t.Fatalf("call ID in tool context = %q, want %q", got, call.ID)
	}

	started := <-broker.Events()
	if started.Type != EventStarted || started.CallID != call.ID || started.Name != call.Name || started.Attempt != 2 {
		t.Fatalf("started event = %#v", started)
	}
	if strings.Contains(started.Arguments, "must-not-be-visible") || !strings.Contains(started.Arguments, "[REDACTED]") {
		t.Fatalf("sensitive argument was not redacted: %s", started.Arguments)
	}

	span.End(agentic.ToolOperationResult{})
	completed := <-broker.Events()
	if completed.Type != EventCompleted || completed.CallID != call.ID || completed.Name != call.Name {
		t.Fatalf("completed event = %#v", completed)
	}
	if call.Input["api_key"] != "must-not-be-visible" {
		t.Fatal("instrumentation mutated the Agentic tool call")
	}
}

func TestInstrumentationPublishesFailureAndSuspension(t *testing.T) {
	broker := NewBroker()
	instrumentation := NewInstrumentation(broker)

	_, failed := instrumentation.StartTool(context.Background(), agentic.ToolOperation{
		Call: agentic.ToolUse{ID: "failed-1", Name: "run_command"}, Attempt: 1,
	})
	_ = <-broker.Events()
	failed.End(agentic.ToolOperationResult{Error: errors.New("request failed password=hunter2")})
	failure := <-broker.Events()
	if failure.Type != EventFailed {
		t.Fatalf("failure event type = %q, want %q", failure.Type, EventFailed)
	}
	if strings.Contains(failure.Error, "hunter2") || !strings.Contains(failure.Error, "[REDACTED]") {
		t.Fatalf("failure detail was not redacted: %q", failure.Error)
	}

	_, suspended := instrumentation.StartTool(context.Background(), agentic.ToolOperation{
		Call: agentic.ToolUse{ID: "suspended-1", Name: "wait_for_input"}, Attempt: 1,
	})
	_ = <-broker.Events()
	suspended.End(agentic.ToolOperationResult{Suspended: true})
	if event := <-broker.Events(); event.Type != EventSuspended {
		t.Fatalf("suspension event type = %q, want %q", event.Type, EventSuspended)
	}
}

func TestCallIDFromContextUsesAgenticToolCallMetadata(t *testing.T) {
	ctx := agentic.WithToolCallContext(context.Background(), agentic.ToolCallContext{
		ID: "call-agentic", Name: "run_command", Attempt: 1,
	})
	if got := CallIDFromContext(ctx); got != "call-agentic" {
		t.Fatalf("call ID = %q, want call-agentic", got)
	}
}

func TestInstrumentationWithoutBrokerIsSafe(t *testing.T) {
	instrumentation := NewInstrumentation(nil)
	ctx, span := instrumentation.StartTool(context.Background(), agentic.ToolOperation{})
	if ctx == nil || span != nil {
		t.Fatalf("StartTool without broker returned context=%v span=%v", ctx, span)
	}
	if got := CallIDFromContext(ctx); got != "" {
		t.Fatalf("call ID without broker = %q, want empty", got)
	}
}

func TestInstrumentationIncludesDurableSessionIDInToolEvents(t *testing.T) {
	broker := NewBroker()
	instrumentation := NewInstrumentation(broker)
	sessionID := "0123456789abcdef01234567"
	ctx := session.WithID(context.Background(), sessionID)

	toolCtx, span := instrumentation.StartTool(ctx, agentic.ToolOperation{
		Call:    agentic.ToolUse{ID: "call-session", Name: "read_file"},
		Attempt: 1,
	})
	if span == nil {
		t.Fatal("expected tool span")
	}
	if got := <-broker.Events(); got.SessionID != sessionID {
		t.Fatalf("started event session ID = %q, want %q", got.SessionID, sessionID)
	}
	span.End(agentic.ToolOperationResult{})
	if got := <-broker.Events(); got.SessionID != sessionID {
		t.Fatalf("completed event session ID = %q, want %q", got.SessionID, sessionID)
	}
	if got, ok := session.IDFromContext(toolCtx); !ok || got != sessionID {
		t.Fatalf("tool context session ID = %q, ok=%v; want %q", got, ok, sessionID)
	}
}
