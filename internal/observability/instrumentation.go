package observability

import (
	"context"

	agentic "github.com/regularkevvv/agentic"
	agenticotel "github.com/regularkevvv/agentic/otel"
)

// AgenticInstrumentation composes Agentic's semantic-convention adapter with
// Coder's existing presentation observer. Agentic OTel content capture remains
// disabled; the UI observer continues to receive its own redacted tool events.
func (p *Provider) AgenticInstrumentation(presentation agentic.Instrumentation) (agentic.Instrumentation, error) {
	if p == nil || !p.enabled {
		return presentation, nil
	}

	options := make([]agenticotel.Option, 0, 3)
	if p.tracerProvider != nil {
		options = append(options, agenticotel.WithTracerProvider(p.tracerProvider))
	}
	if p.meterProvider != nil {
		options = append(options, agenticotel.WithMeterProvider(p.meterProvider))
	}
	if p.loggerProvider != nil {
		options = append(options, agenticotel.WithLoggerProvider(p.loggerProvider))
	}
	telemetry, err := agenticotel.New(options...)
	if err != nil {
		return nil, err
	}
	return &compositeInstrumentation{
		telemetry:    telemetry,
		presentation: presentation,
		requests:     p.requests,
	}, nil
}

type compositeInstrumentation struct {
	telemetry    agentic.Instrumentation
	presentation agentic.Instrumentation
	requests     *RequestTracker
}

var _ agentic.Instrumentation = (*compositeInstrumentation)(nil)

func (i *compositeInstrumentation) StartAgent(ctx context.Context, operation agentic.AgentOperation) (context.Context, agentic.AgentOperationSpan) {
	var telemetrySpan agentic.AgentOperationSpan
	var presentationSpan agentic.AgentOperationSpan
	if i.telemetry != nil {
		ctx, telemetrySpan = i.telemetry.StartAgent(ctx, operation)
	}
	if i.presentation != nil {
		ctx, presentationSpan = i.presentation.StartAgent(ctx, operation)
	}
	return ctx, agentSpan{telemetry: telemetrySpan, presentation: presentationSpan}
}

func (i *compositeInstrumentation) StartModelRequest(ctx context.Context, operation agentic.ModelOperation) (context.Context, agentic.ModelOperationSpan) {
	var telemetrySpan agentic.ModelOperationSpan
	var presentationSpan agentic.ModelOperationSpan
	if i.telemetry != nil {
		ctx, telemetrySpan = i.telemetry.StartModelRequest(ctx, operation)
	}
	if i.presentation != nil {
		ctx, presentationSpan = i.presentation.StartModelRequest(ctx, operation)
	}
	var release func()
	if i.requests != nil {
		release = i.requests.Start()
	}
	return ctx, modelSpan{telemetry: telemetrySpan, presentation: presentationSpan, release: release}
}

func (i *compositeInstrumentation) StartTool(ctx context.Context, operation agentic.ToolOperation) (context.Context, agentic.ToolOperationSpan) {
	var telemetrySpan agentic.ToolOperationSpan
	var presentationSpan agentic.ToolOperationSpan
	if i.telemetry != nil {
		ctx, telemetrySpan = i.telemetry.StartTool(ctx, operation)
	}
	if i.presentation != nil {
		ctx, presentationSpan = i.presentation.StartTool(ctx, operation)
	}
	return ctx, toolSpan{telemetry: telemetrySpan, presentation: presentationSpan}
}

type agentSpan struct {
	telemetry    agentic.AgentOperationSpan
	presentation agentic.AgentOperationSpan
}

func (s agentSpan) End(result agentic.AgentOperationResult) {
	if s.presentation != nil {
		s.presentation.End(result)
	}
	if s.telemetry != nil {
		s.telemetry.End(result)
	}
}

type modelSpan struct {
	telemetry    agentic.ModelOperationSpan
	presentation agentic.ModelOperationSpan
	release      func()
}

var _ agentic.ModelOperationSpan = modelSpan{}

// ObserveStreamEvent preserves Agentic's streaming lifecycle across the
// composite observer. The telemetry adapter applies its own content-capture
// policy; this wrapper must not inspect or persist event payloads.
func (s modelSpan) ObserveStreamEvent(event agentic.StreamEvent) {
	if s.presentation != nil {
		s.presentation.ObserveStreamEvent(event)
	}
	if s.telemetry != nil {
		s.telemetry.ObserveStreamEvent(event)
	}
}

func (s modelSpan) End(result agentic.ModelOperationResult) {
	if s.release != nil {
		defer s.release()
	}
	if s.presentation != nil {
		s.presentation.End(result)
	}
	if s.telemetry != nil {
		s.telemetry.End(result)
	}
}

type toolSpan struct {
	telemetry    agentic.ToolOperationSpan
	presentation agentic.ToolOperationSpan
}

func (s toolSpan) End(result agentic.ToolOperationResult) {
	if s.presentation != nil {
		s.presentation.End(result)
	}
	if s.telemetry != nil {
		s.telemetry.End(result)
	}
}
