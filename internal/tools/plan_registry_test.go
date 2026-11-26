package tools

import (
	"context"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/workspace"
)

type planRegistrationModel struct{}

func (planRegistrationModel) Name() string { return "plan-registration-test" }

func (planRegistrationModel) Request(context.Context, *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	return &agentic.ChatResponse{}, nil
}

func TestRegistryRegistersDurablePlanTools(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plans, err := session.NewStore(t.TempDir(), w.Root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Web.Enabled = false
	cfg.SSH.Enabled = false

	runner := agentic.NewAgent("plan tool registration test", planRegistrationModel{})
	registry := NewRegistry(w, cfg, approval.NewBroker(), plans, nil)
	if err := registry.Register(runner, false); err != nil {
		t.Fatalf("register agent tools: %v", err)
	}
}

func TestWorkspaceMutationsRequireApprovedPlanAndRespectPause(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	plans, err := session.NewStore(t.TempDir(), w.Root)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Web.Enabled = false
	cfg.SSH.Enabled = false
	registry := NewRegistry(w, cfg, approval.NewBroker(), plans, nil)
	sessionID, err := plans.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	ctx := session.WithID(context.Background(), sessionID)

	if _, err := plans.StartPlanning(sessionID, "Implement session recovery"); err != nil {
		t.Fatal(err)
	}
	if err := registry.requireApprovedPlan(ctx); err == nil {
		t.Fatal("workspace mutation was allowed during recommendation review")
	}
	workflow, err := plans.ProposeRecommendation(sessionID, session.PlanningRecommendation{
		Topic: "Persistence", Title: "Durable journal", Proposal: "Keep execution state in a durable journal.",
		Rationale: "Supports restart recovery.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plans.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.FinalizeRecommendations(sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := plans.CreatePlan(sessionID, session.Plan{
		Title: "Session recovery", Objective: "Recover interrupted sessions", Tasks: []session.PlanTask{{ID: "task-001", Title: "Implement recovery"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := registry.requireApprovedPlan(ctx); err == nil {
		t.Fatal("workspace mutation was allowed before final-plan approval")
	}
	if _, _, err := plans.DecidePlanApproval(sessionID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	if err := registry.requireApprovedPlan(ctx); err != nil {
		t.Fatalf("workspace mutation was blocked after plan approval: %v", err)
	}
	if _, err := plans.SetPlanStatus(sessionID, session.PlanPaused); err != nil {
		t.Fatal(err)
	}
	if err := registry.requireApprovedPlan(ctx); err == nil {
		t.Fatal("workspace mutation was allowed while the approved plan was paused")
	}
}
