package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	agentic "github.com/regularkevvv/agentic"

	"github.com/ubpat16/coder/internal/engine"
)

// agentRuntime is the narrow execution surface required by the operation
// adapters. The concrete implementation is internal/agent.Engine.
type agentRuntime interface {
	RunStream(context.Context, string, string, []agentic.Message) (*agentic.StreamResult, []string, error)
	RecoverSession(context.Context, string, []agentic.Message) ([]agentic.Message, []string, error)
}

// agentRuntimeHolder keeps the operation service pointed at the currently
// selected model engine. Model switching replaces the target atomically;
// already-running operations retain the engine they started with.
type agentRuntimeHolder struct {
	mu     sync.RWMutex
	engine agentRuntime
}

func (h *agentRuntimeHolder) Set(engine agentRuntime) {
	h.mu.Lock()
	h.engine = engine
	h.mu.Unlock()
}

func (h *agentRuntimeHolder) current() agentRuntime {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.engine
}

func (h *agentRuntimeHolder) RunStream(
	ctx context.Context,
	conversationID string,
	prompt string,
	history []agentic.Message,
) (*agentic.StreamResult, []string, error) {
	engine := h.current()
	if engine == nil {
		return nil, nil, errors.New("no active agent engine is configured")
	}
	return engine.RunStream(ctx, conversationID, prompt, history)
}

func (h *agentRuntimeHolder) RecoverSession(
	ctx context.Context,
	conversationID string,
	history []agentic.Message,
) ([]agentic.Message, []string, error) {
	engine := h.current()
	if engine == nil {
		return nil, nil, errors.New("no active agent engine is configured")
	}
	return engine.RecoverSession(ctx, conversationID, history)
}

type agentOperationExecutor struct {
	agent agentRuntime
}

func (x agentOperationExecutor) ExecuteOperation(
	ctx context.Context,
	operation engine.Operation,
	prompt string,
	emit func(engine.Event),
) (engine.OperationResult, error) {
	stream, uncertainTools, err := x.agent.RunStream(ctx, operation.SessionID, prompt, nil)
	result := engine.OperationResult{Warnings: append([]string(nil), uncertainTools...)}
	if err != nil {
		return result, err
	}
	if stream == nil || stream.Events == nil {
		return result, errors.New("agent returned an empty execution stream")
	}

	var assistantText strings.Builder
	toolNames := make(map[string]string)
	var streamErr error
	for value := range stream.Events {
		switch value.Type {
		case agentic.StreamEventTextDelta:
			if value.Delta == "" {
				continue
			}
			assistantText.WriteString(value.Delta)
			emit(engine.Event{
				Type: engine.EventAssistantDelta,
				Text: &engine.TextDelta{Channel: engine.TextChannelAssistant, Text: value.Delta},
			})
		case agentic.StreamEventThinkingDelta:
			if value.Delta == "" {
				continue
			}
			emit(engine.Event{
				Type: engine.EventThinkingDelta,
				Text: &engine.TextDelta{Channel: engine.TextChannelThinking, Text: value.Delta},
			})
		case agentic.StreamEventToolCallStart:
			if value.ToolUse == nil || value.ToolUse.ID == "" {
				continue
			}
			toolNames[value.ToolUse.ID] = value.ToolUse.Name
			emit(engine.Event{
				Type: engine.EventToolActivity,
				Tool: &engine.ToolActivity{
					CallID:  value.ToolUse.ID,
					Name:    value.ToolUse.Name,
					Attempt: 1,
					State:   engine.ToolActivityStarted,
				},
			})
		case agentic.StreamEventToolResult:
			if value.ToolCallID == "" {
				continue
			}
			emit(engine.Event{
				Type: engine.EventToolActivity,
				Tool: &engine.ToolActivity{
					CallID:  value.ToolCallID,
					Name:    toolNames[value.ToolCallID],
					Attempt: 1,
					State:   engine.ToolActivityCompleted,
				},
			})
		case agentic.StreamEventError:
			streamErr = value.Error
			if streamErr == nil {
				streamErr = errors.New("agent stream reported an unspecified error")
			}
		}
	}
	result.FinalMessage = assistantText.String()
	if streamErr != nil {
		return result, streamErr
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if snapshot, ok := stream.Snapshot(); ok && snapshot.Status != agentic.ExecutionCompleted {
		return result, fmt.Errorf("agent execution ended with status %d", snapshot.Status)
	}
	return result, nil
}

type agentOperationReconciler struct {
	agent agentRuntime
}

func (x agentOperationReconciler) ReconcileOperation(
	ctx context.Context,
	operation engine.Operation,
) (engine.OperationReconciliation, error) {
	_, uncertainTools, err := x.agent.RecoverSession(ctx, operation.SessionID, nil)
	if err != nil {
		if ctx.Err() != nil {
			return engine.OperationReconciliation{}, ctx.Err()
		}
		return engine.OperationReconciliation{
			State:    engine.RecoveryStateNeedsAttention,
			Warnings: []string{err.Error()},
		}, nil
	}
	if len(uncertainTools) > 0 {
		return engine.OperationReconciliation{
			State:              engine.RecoveryStateRecovered,
			UncertainToolNames: append([]string(nil), uncertainTools...),
			Warnings: []string{
				"Indeterminate tool outcomes were recorded as unknown; inspect their side effects before assuming success or failure: " + strings.Join(uncertainTools, ", "),
			},
		}, nil
	}
	return engine.OperationReconciliation{State: engine.RecoveryStateClean}, nil
}
