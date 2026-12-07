package activity

import (
	"context"
	"time"

	agentic "github.com/regularkevvv/agentic"

	"github.com/ubpat16/coder/internal/session"
)

// Instrumentation adapts Agentic's tool lifecycle hooks to presentation-only
// Activity events. It deliberately does not mutate messages or model history.
type Instrumentation struct {
	broker *Broker
}

type callIDContextKey struct{}

// CallIDFromContext returns the current Agentic tool-call ID. Prefer the
// framework-owned invocation metadata; the private value remains as a fallback
// for direct instrumentation tests and non-driver callers.
func CallIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if call, ok := agentic.CurrentToolCall(ctx); ok && call.ID != "" {
		return call.ID
	}
	callID, _ := ctx.Value(callIDContextKey{}).(string)
	return callID
}

func NewInstrumentation(broker *Broker) *Instrumentation {
	return &Instrumentation{broker: broker}
}

func (i *Instrumentation) StartAgent(ctx context.Context, _ agentic.AgentOperation) (context.Context, agentic.AgentOperationSpan) {
	return ctx, nil
}

func (i *Instrumentation) StartModelRequest(ctx context.Context, _ agentic.ModelOperation) (context.Context, agentic.ModelOperationSpan) {
	return ctx, nil
}

func (i *Instrumentation) StartTool(ctx context.Context, operation agentic.ToolOperation) (context.Context, agentic.ToolOperationSpan) {
	if i == nil || i.broker == nil {
		return ctx, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	started := time.Now()
	call := operation.Call
	arguments := FormatPayload(call.Input)
	sessionID, _ := session.IDFromContext(ctx)
	i.broker.Publish(ctx, Event{
		Type: EventStarted, SessionID: sessionID, CallID: call.ID, Name: call.Name,
		Attempt: operation.Attempt, Arguments: arguments, At: started,
	})

	toolCtx := context.WithValue(ctx, callIDContextKey{}, call.ID)
	return toolCtx, &toolSpan{
		broker: i.broker, ctx: ctx, callID: call.ID, name: call.Name,
		attempt: operation.Attempt, arguments: arguments,
	}
}

type toolSpan struct {
	broker    *Broker
	ctx       context.Context
	callID    string
	name      string
	attempt   int
	arguments string
}

func (s *toolSpan) End(result agentic.ToolOperationResult) {
	if s == nil || s.broker == nil {
		return
	}

	sessionID, _ := session.IDFromContext(s.ctx)
	event := Event{
		SessionID: sessionID, CallID: s.callID, Name: s.name, Attempt: s.attempt,
		Arguments: s.arguments, At: time.Now(),
	}
	switch {
	case result.Error != nil:
		event.Type = EventFailed
		event.Error = FormatText(result.Error.Error())
	case result.Suspended:
		event.Type = EventSuspended
		event.Result = FormatPayload(result.Result)
	default:
		event.Type = EventCompleted
		event.Result = FormatPayload(result.Result)
	}

	// Deliver the terminal state even if the handler's context was cancelled.
	ctx := context.Background()
	if s.ctx != nil {
		ctx = context.WithoutCancel(s.ctx)
	}
	s.broker.Publish(ctx, event)
}
