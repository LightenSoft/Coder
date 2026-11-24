package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/usage"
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
	requestCtx, enriched, err := m.withPlan(ctx, request)
	if err != nil {
		return nil, err
	}
	response, err := m.inner.Request(requestCtx, enriched)
	if err != nil || response == nil {
		return response, err
	}
	return applyCompletionResponse(requestCtx, response), nil
}

func (m *planAwareModel) RequestStream(ctx context.Context, request *agentic.ChatRequest) (*agentic.StreamResult, error) {
	streaming, ok := m.inner.(agentic.StreamModel)
	if !ok {
		return nil, fmt.Errorf("model %q does not support streaming", m.inner.Name())
	}
	requestCtx, enriched, err := m.withPlan(ctx, request)
	if err != nil {
		return nil, err
	}
	stream, err := streaming.RequestStream(requestCtx, enriched)
	if err != nil {
		return nil, err
	}
	return applyCompletionStream(requestCtx, stream), nil
}

func (m *planAwareModel) withPlan(ctx context.Context, request *agentic.ChatRequest) (context.Context, *agentic.ChatRequest, error) {
	if request == nil {
		return ctx, nil, nil
	}

	copy := *request
	copy.Messages = normalizeCompletionMessages(request.Messages)
	copy.Tools = withCompletionTool(request.Tools)
	if m.plans == nil {
		return ctx, &copy, nil
	}
	sessionID, ok := session.IDFromContext(ctx)
	if !ok {
		return ctx, &copy, nil
	}

	// A pending decision is an intentional handoff to the user. Do not start
	// another model request until the persisted decision changes the workflow.
	if err := m.plans.WaitForPlanningGate(ctx, sessionID); err != nil {
		return ctx, nil, fmt.Errorf("wait for planning approval: %w", err)
	}

	var contextParts []string
	workflow, workflowErr := m.plans.LoadPlanningWorkflow(sessionID)
	if workflowErr != nil && !errors.Is(workflowErr, session.ErrPlanningNotFound) {
		return ctx, nil, fmt.Errorf("load durable planning workflow for model context: %w", workflowErr)
	}
	var revisionRequired *session.PlanningRecommendation
	if workflow != nil && workflow.Stage != session.PlanningCompleted && workflow.Stage != session.PlanningCancelled {
		if content := session.PlanningContext(workflow, 8*1024); content != "" {
			contextParts = append(contextParts, content)
		}
		if workflow.Stage == session.PlanningRecommendations {
			revisionRequired = session.RecommendationNeedingRevision(workflow)
		}
	}

	plan, planErr := m.plans.LoadPlan(sessionID)
	if planErr != nil && !errors.Is(planErr, session.ErrPlanNotFound) {
		return ctx, nil, fmt.Errorf("load durable implementation plan for model context: %w", planErr)
	}
	// Resolve the active plan task for every provider request, not only once
	// when the user submits a turn. A single agent run can start or complete
	// tasks between model iterations, and usage must follow that live state.
	ctx = usage.WithTaskID(ctx, "")
	if plan != nil {
		for _, task := range plan.Tasks {
			if task.Status == session.TaskInProgress {
				ctx = usage.WithTaskID(ctx, task.ID)
				break
			}
		}
	}
	if plan != nil && plan.Status != session.PlanCompleted && plan.Status != session.PlanCancelled {
		if content := session.PlanContext(plan, 12*1024); content != "" {
			contextParts = append(contextParts, content)
		}
	}

	if revisionRequired != nil {
		// A changes-requested recommendation is a deterministic workflow action,
		// not a conversational suggestion. Force the replacement tool call so
		// the model cannot merely narrate that it will wait for confirmation.
		var replacementTool *agentic.Tool
		for index := range request.Tools {
			if request.Tools[index].Function.Name == "planning_propose_recommendation" {
				tool := request.Tools[index]
				replacementTool = &tool
				break
			}
		}
		if replacementTool == nil {
			return ctx, nil, fmt.Errorf("planning recommendation %q requires a revised proposal, but planning_propose_recommendation is not registered for this model request", revisionRequired.ID)
		}
		copy.Tools = []agentic.Tool{*replacementTool}
		required := agentic.ToolChoiceRequired
		copy.ToolChoice = &required
	}

	if len(contextParts) == 0 {
		return ctx, &copy, nil
	}
	content := strings.Join(contextParts, "\n\n")
	inserted := false
	messages := make([]agentic.Message, 0, len(copy.Messages)+1)
	for _, message := range copy.Messages {
		messages = append(messages, message)
		if !inserted && message.Role == agentic.RoleSystem {
			messages = append(messages, agentic.NewTextMessage(agentic.RoleSystem, content))
			inserted = true
		}
	}
	if !inserted {
		messages = append([]agentic.Message{agentic.NewTextMessage(agentic.RoleSystem, content)}, messages...)
	}
	copy.Messages = messages
	return ctx, &copy, nil
}

var (
	_ agentic.Model       = (*planAwareModel)(nil)
	_ agentic.StreamModel = (*planAwareModel)(nil)
)
