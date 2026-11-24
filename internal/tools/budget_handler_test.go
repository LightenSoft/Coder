package tools

import (
	"context"
	"sync/atomic"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/toolbudget"
)

type countingToolHandler struct {
	calls atomic.Int64
}

func (h *countingToolHandler) Name() string { return "counting_tool" }

func (h *countingToolHandler) Execute(context.Context, map[string]interface{}, any) (interface{}, error) {
	h.calls.Add(1)
	return "executed", nil
}

func TestBudgetedToolHandlerBlocksExecutionPastReservedFinishCall(t *testing.T) {
	inner := &countingToolHandler{}
	handler := withToolBudget(inner)
	ctx := toolbudget.WithContext(context.Background(), toolbudget.New(3))

	for index := 0; index < 2; index++ {
		if _, err := handler.Execute(ctx, nil, nil); err != nil {
			t.Fatalf("Execute() call %d: %v", index+1, err)
		}
	}
	if _, err := handler.Execute(ctx, nil, nil); err == nil {
		t.Fatal("third regular call was not blocked")
	}
	if got := inner.calls.Load(); got != 2 {
		t.Fatalf("underlying handler executed %d times, want 2", got)
	}
}

func TestBudgetedToolHandlerAllowsCallsWithoutRunBudget(t *testing.T) {
	inner := &countingToolHandler{}
	handler := withToolBudget(inner)
	if _, err := handler.Execute(context.Background(), nil, nil); err != nil {
		t.Fatalf("Execute() without budget: %v", err)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("underlying handler executed %d times, want 1", got)
	}
}

type configurableCountingToolHandler struct {
	*countingToolHandler
	config *agentic.ToolConfig
}

type suspendableCountingToolHandler struct {
	*countingToolHandler
}

func (h *suspendableCountingToolHandler) MaySuspendToolExecution() bool {
	return true
}

type configurableSuspendableCountingToolHandler struct {
	*configurableCountingToolHandler
}

func (h *configurableSuspendableCountingToolHandler) MaySuspendToolExecution() bool {
	return true
}

func (h *configurableCountingToolHandler) ToolConfig() *agentic.ToolConfig {
	return h.config
}

func TestBudgetWrapperPreservesToolConfiguration(t *testing.T) {
	config := &agentic.ToolConfig{}
	inner := &configurableCountingToolHandler{
		countingToolHandler: &countingToolHandler{},
		config:              config,
	}
	handler := withToolBudget(inner)
	configurable, ok := handler.(configurableToolHandler)
	if !ok {
		t.Fatal("wrapped handler no longer implements ConfigurableToolHandler")
	}
	if configurable.ToolConfig() != config {
		t.Fatal("wrapped handler did not preserve the underlying ToolConfig")
	}
}

func TestFailedToolExecutionStillConsumesBudget(t *testing.T) {
	inner := &failingCountingToolHandler{}
	handler := withToolBudget(inner)
	ctx := toolbudget.WithContext(context.Background(), toolbudget.New(2))
	if _, err := handler.Execute(ctx, nil, nil); err == nil {
		t.Fatal("expected underlying tool failure")
	}
	if _, err := handler.Execute(ctx, nil, nil); err == nil {
		t.Fatal("second regular tool call should be blocked after the failed attempt consumed the only slot")
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("underlying handler executed %d times, want 1", got)
	}
}

type failingCountingToolHandler struct {
	calls atomic.Int64
}

func (h *failingCountingToolHandler) Name() string { return "failing_tool" }

func (h *failingCountingToolHandler) Execute(context.Context, map[string]interface{}, any) (interface{}, error) {
	h.calls.Add(1)
	return nil, context.DeadlineExceeded
}

func TestBudgetWrapperPreservesSuspendableHandlerMarker(t *testing.T) {
	inner := &suspendableCountingToolHandler{countingToolHandler: &countingToolHandler{}}
	handler := withToolBudget(inner)
	suspendable, ok := handler.(agentic.SuspendableToolHandler)
	if !ok {
		t.Fatal("wrapped handler no longer implements SuspendableToolHandler")
	}
	if !suspendable.MaySuspendToolExecution() {
		t.Fatal("wrapped handler did not preserve the underlying suspendable marker")
	}
}

func TestBudgetWrapperPreservesConfigurableAndSuspendableMarkersTogether(t *testing.T) {
	inner := &configurableSuspendableCountingToolHandler{
		configurableCountingToolHandler: &configurableCountingToolHandler{
			countingToolHandler: &countingToolHandler{},
			config:              &agentic.ToolConfig{},
		},
	}
	handler := withToolBudget(inner)
	if _, ok := handler.(configurableToolHandler); !ok {
		t.Fatal("wrapped handler lost ConfigurableToolHandler")
	}
	if _, ok := handler.(agentic.SuspendableToolHandler); !ok {
		t.Fatal("wrapped handler lost SuspendableToolHandler")
	}
}
