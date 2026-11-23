package agent

import (
	"context"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

type planCaptureModel struct {
	request *agentic.ChatRequest
}

func (m *planCaptureModel) Name() string { return "capture-model" }

func (m *planCaptureModel) Request(_ context.Context, request *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.request = request
	return &agentic.ChatResponse{}, nil
}

func (m *planCaptureModel) RequestStream(_ context.Context, request *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.request = request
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
	if inner.request.Messages[1].Role != agentic.RoleSystem || !strings.Contains(planMessage, "CURRENT TASK: task-1") {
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

func TestPlanAwareModelLeavesRequestsUnchangedWithoutSessionPlan(t *testing.T) {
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
}
