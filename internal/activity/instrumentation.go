package activity

import (
	"context"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

// Instrumentation adapts Agentic's tool lifecycle hooks to presentation-only
// Activity events. It deliberately does not mutate messages or model history.
type Instrumentation struct {
	broker *Broker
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

	started := time.Now()
	call := operation.Call
	arguments := FormatPayload(call.Input)
	i.broker.Publish(ctx, Event{
		Type: EventStarted, CallID: call.ID, Name: call.Name,
		Attempt: operation.Attempt, Arguments: arguments, At: started,
	})

	return ctx, &toolSpan{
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

	event := Event{
		CallID: s.callID, Name: s.name, Attempt: s.attempt,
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
