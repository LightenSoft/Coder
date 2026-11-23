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
	registry := NewRegistry(w, cfg, approval.NewBroker(), plans)
	if err := registry.Register(runner, false); err != nil {
		t.Fatalf("register agent tools: %v", err)
	}
}
