package agent

import (
	"context"
	"errors"
	"fmt"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

// planAwareModel refreshes the bounded durable plan synopsis for every model
// request. Because the synopsis is added at the provider boundary, Agentic
// conversation compaction cannot permanently remove the plan from later calls.
type planAwareModel struct {
	inner agentic.Model
	plans *session.Store
}

func (m *planAwareModel) Name() string { return m.inner.Name() }

func (m *planAwareModel) ModelMetadata() agentic.ModelMetadata {
	if metadata, ok := m.inner.(agentic.ModelMetadataProvider); ok {
		return metadata.ModelMetadata()
	}
	return agentic.ModelMetadata{}
}

func (m *planAwareModel) Request(ctx context.Context, request *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	enriched, err := m.withPlan(ctx, request)
	if err != nil {
		return nil, err
	}
	return m.inner.Request(ctx, enriched)
}

func (m *planAwareModel) RequestStream(ctx context.Context, request *agentic.ChatRequest) (*agentic.StreamResult, error) {
	streaming, ok := m.inner.(agentic.StreamModel)
	if !ok {
		return nil, fmt.Errorf("model %q does not support streaming", m.inner.Name())
	}
	enriched, err := m.withPlan(ctx, request)
	if err != nil {
		return nil, err
	}
	return streaming.RequestStream(ctx, enriched)
}

func (m *planAwareModel) withPlan(ctx context.Context, request *agentic.ChatRequest) (*agentic.ChatRequest, error) {
	if request == nil || m.plans == nil {
		return request, nil
	}
	sessionID, ok := session.IDFromContext(ctx)
	if !ok {
		return request, nil
	}
	plan, err := m.plans.LoadPlan(sessionID)
	if errors.Is(err, session.ErrPlanNotFound) {
		return request, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load durable implementation plan for model context: %w", err)
	}
	content := session.PlanContext(plan, 12*1024)
	if content == "" {
		return request, nil
	}

	copy := *request
	copy.Messages = make([]agentic.Message, 0, len(request.Messages)+1)
	inserted := false
	for _, message := range request.Messages {
		copy.Messages = append(copy.Messages, message)
		if !inserted && message.Role == agentic.RoleSystem {
			copy.Messages = append(copy.Messages, agentic.NewTextMessage(agentic.RoleSystem, content))
			inserted = true
		}
	}
	if !inserted {
		copy.Messages = append([]agentic.Message{agentic.NewTextMessage(agentic.RoleSystem, content)}, copy.Messages...)
	}
	return &copy, nil
}

var (
	_ agentic.Model       = (*planAwareModel)(nil)
	_ agentic.StreamModel = (*planAwareModel)(nil)
)
