package agent

import (
	"context"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/toolbudget"
	"github.com/ubpat16/coder/internal/usage"
)

type planCaptureModel struct {
	request *agentic.ChatRequest
	taskID  string
}

func (m *planCaptureModel) Name() string { return "capture-model" }

func (m *planCaptureModel) Request(ctx context.Context, request *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.request = request
	m.taskID = usage.TaskIDFromContext(ctx)
	return &agentic.ChatResponse{}, nil
}

func (m *planCaptureModel) RequestStream(ctx context.Context, request *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.request = request
	m.taskID = usage.TaskIDFromContext(ctx)
	return agentic.NewStreamResult(make(chan agentic.StreamEvent)), nil
}

func TestPlanAwareModelRefreshesPlanForEveryRequestWithoutMutatingHistory(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-aware")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreatePlan(sessionID, session.Plan{
		Title: "Implement session recovery", Objective: "Restore interrupted work",
		Tasks: []session.PlanTask{{ID: "task-1", Title: "Persist checkpoints"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	inner := &planCaptureModel{}
	model := &planAwareModel{inner: inner, plans: store}
	original := &agentic.ChatRequest{
		Model: "test-model",
		Messages: []agentic.Message{
			agentic.NewTextMessage(agentic.RoleSystem, "Base system instructions"),
			agentic.NewTextMessage(agentic.RoleUser, "Continue implementation"),
		},
	}
	ctx := session.WithID(context.Background(), sessionID)
	if _, err := model.Request(ctx, original); err != nil {
		t.Fatal(err)
	}
	if inner.request == nil || len(inner.request.Messages) != 3 {
		t.Fatalf("model received %d messages, want original two plus plan context", len(inner.request.Messages))
	}
	planMessage := inner.request.Messages[1].GetTextContent()
	if inner.request.Messages[1].Role != agentic.RoleSystem || !strings.Contains(planMessage, "NEXT AVAILABLE WORK: task-1") {
		t.Fatalf("plan context message = %#v", inner.request.Messages[1])
	}
	if len(original.Messages) != 2 {
		t.Fatalf("original request was mutated: %d messages", len(original.Messages))
	}

	_, err = store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Tasks[0].Status = session.TaskInProgress
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := model.RequestStream(ctx, original); err != nil {
		t.Fatal(err)
	}
	if inner.request.Messages[1].Role != agentic.RoleSystem || !strings.Contains(inner.request.Messages[1].GetTextContent(), "in_progress") {
		t.Fatalf("streaming request did not receive refreshed plan state: %q", inner.request.Messages[1].GetTextContent())
	}
}

func TestPlanAwareModelRefreshesTaskUsageContextForEveryProviderRequest(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/task-usage")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(sessionID, session.Plan{
		Title: "Implement usage attribution", Objective: "Tag each model call with the active task",
		Tasks: []session.PlanTask{{ID: "task-usage", Title: "Capture usage"}},
	}); err != nil {
		t.Fatal(err)
	}

	inner := &planCaptureModel{}
	model := &planAwareModel{inner: inner, plans: store}
	request := &agentic.ChatRequest{Model: "test-model", Messages: []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "continue"),
	}}
	ctx := usage.WithTaskID(session.WithID(context.Background(), sessionID), "stale-task")

	if _, err := model.Request(ctx, request); err != nil {
		t.Fatal(err)
	}
	if inner.taskID != "" {
		t.Fatalf("pending task inherited stale usage task ID %q", inner.taskID)
	}

	if _, err := store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Tasks[0].Status = session.TaskInProgress
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.RequestStream(ctx, request); err != nil {
		t.Fatal(err)
	}
	if inner.taskID != "task-usage" {
		t.Fatalf("active task usage context = %q, want task-usage", inner.taskID)
	}

	if _, err := store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Tasks[0].Status = session.TaskCompleted
		plan.Tasks[0].Verification = "verified"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Request(ctx, request); err != nil {
		t.Fatal(err)
	}
	if inner.taskID != "" {
		t.Fatalf("completed task remained attributed to provider call as %q", inner.taskID)
	}
}

func TestPlanAwareModelAddsCompletionToolWithoutSessionPlan(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/no-plan")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	inner := &planCaptureModel{}
	model := &planAwareModel{inner: inner, plans: store}
	request := &agentic.ChatRequest{Model: "test-model", Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "hello")}}
	if _, err := model.Request(session.WithID(context.Background(), sessionID), request); err != nil {
		t.Fatal(err)
	}
	if len(inner.request.Messages) != 1 {
		t.Fatalf("request without plan got %d messages, want 1", len(inner.request.Messages))
	}
	if len(inner.request.Tools) != 1 || inner.request.Tools[0].Function.Name != completionToolName {
		t.Fatalf("request tools = %#v, want only %q", inner.request.Tools, completionToolName)
	}
	if len(request.Tools) != 0 {
		t.Fatalf("original request was mutated: %#v", request.Tools)
	}
}

func TestPlanAwareModelForcesReplacementToolAfterUserRequestsChanges(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/revise-recommendation")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartPlanning(sessionID, "Implement the email package integration"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, session.PlanningRecommendation{
		Topic: "Email delivery", Title: "Use package A", Proposal: "Use package A for message delivery.",
		Rationale: "It offers the required SMTP integration.",
	})
	if err != nil {
		t.Fatal(err)
	}
	originalID := workflow.Recommendations[0].ID
	workflow, err = store.DecideRecommendation(sessionID, originalID, session.PlanningSuggestChanges, "Use package B because it is already part of our stack.")
	if err != nil {
		t.Fatal(err)
	}
	if session.RecommendationNeedingRevision(&workflow) == nil {
		t.Fatal("requested changes were not exposed as a required revision")
	}

	otherTool := agentic.Tool{Type: agentic.ToolTypeFunction, Function: agentic.Function{Name: "run_command"}}
	revisionTool := agentic.Tool{Type: agentic.ToolTypeFunction, Function: agentic.Function{Name: "planning_propose_recommendation"}}
	inner := &planCaptureModel{}
	model := &planAwareModel{inner: inner, plans: store}
	request := &agentic.ChatRequest{
		Model: "test-model",
		Messages: []agentic.Message{
			agentic.NewTextMessage(agentic.RoleSystem, "Base instructions"),
			agentic.NewTextMessage(agentic.RoleUser, "Continue planning"),
		},
		Tools: []agentic.Tool{otherTool, revisionTool},
	}
	if _, err := model.Request(session.WithID(context.Background(), sessionID), request); err != nil {
		t.Fatal(err)
	}
	if inner.request == nil {
		t.Fatal("inner model did not receive a request")
	}
	if len(inner.request.Tools) != 1 || inner.request.Tools[0].Function.Name != "planning_propose_recommendation" {
		t.Fatalf("tools = %#v, want only planning_propose_recommendation", inner.request.Tools)
	}
	if inner.request.ToolChoice == nil || *inner.request.ToolChoice != agentic.ToolChoiceRequired {
		t.Fatalf("tool choice = %v, want required", inner.request.ToolChoice)
	}
	planningContext := inner.request.Messages[1].GetTextContent()
	for _, want := range []string{"REVISION REQUIRED", originalID, "Use package B", "MUST be a tool call", "NOT awaiting confirmation"} {
		if !strings.Contains(planningContext, want) {
			t.Fatalf("planning context missing %q:\n%s", want, planningContext)
		}
	}
	if len(request.Tools) != 2 || request.ToolChoice != nil {
		t.Fatalf("original request was mutated: tools=%d choice=%v", len(request.Tools), request.ToolChoice)
	}
}

func TestPlanAwareModelForcesToolFreeFinalizationAtBudgetBoundary(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/tool-budget")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(sessionID, session.Plan{
		Title: "Finish the requested change", Objective: "Preserve the approved plan during handoff",
		Tasks: []session.PlanTask{{ID: "task-1", Title: "Implement the change"}},
	}); err != nil {
		t.Fatal(err)
	}

	inner := &planCaptureModel{}
	model := &planAwareModel{inner: inner, plans: store}
	request := &agentic.ChatRequest{
		Model: "test-model",
		Messages: []agentic.Message{
			agentic.NewTextMessage(agentic.RoleSystem, "Base instructions"),
			agentic.NewTextMessage(agentic.RoleUser, "Continue implementation"),
		},
		Tools: []agentic.Tool{{Type: agentic.ToolTypeFunction, Function: agentic.Function{Name: "read_file"}}},
	}
	budget := toolbudget.New(3)
	if err := budget.TryStart("read_file"); err != nil {
		t.Fatal(err)
	}
	if err := budget.TryStart("search_files"); err != nil {
		t.Fatal(err)
	}
	ctx := toolbudget.WithContext(session.WithID(context.Background(), sessionID), budget)

	if _, err := model.Request(ctx, request); err != nil {
		t.Fatal(err)
	}
	if inner.request == nil {
		t.Fatal("inner model did not receive a request")
	}
	if len(inner.request.Tools) != 1 || inner.request.Tools[0].Function.Name != completionToolName {
		t.Fatalf("tools = %#v, want only %s", inner.request.Tools, completionToolName)
	}
	if inner.request.ToolChoice == nil || *inner.request.ToolChoice != agentic.ToolChoiceRequired {
		t.Fatalf("tool choice = %v, want required", inner.request.ToolChoice)
	}
	var instructions string
	for _, message := range inner.request.Messages {
		if message.Role == agentic.RoleSystem {
			instructions += message.GetTextContent() + "\n"
		}
	}
	for _, want := range []string{
		"TOOL-CALL BUDGET REACHED",
		"next regular tool call will be blocked",
		"Objective:", "Completed work:", "Files changed:", "Verification:",
		"Remaining work:", "Blockers:", "Next action:",
		"NEXT AVAILABLE WORK: task-1",
	} {
		if !strings.Contains(instructions, want) {
			t.Fatalf("finalization instructions missing %q:\n%s", want, instructions)
		}
	}
	if len(request.Tools) != 1 || request.Tools[0].Function.Name != "read_file" || request.ToolChoice != nil {
		t.Fatalf("original request was mutated: tools=%#v choice=%v", request.Tools, request.ToolChoice)
	}
}
