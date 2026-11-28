package approval

import (
	"context"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

func TestAskRestoresCallIDFromAgenticToolContext(t *testing.T) {
	broker := NewBroker()
	ctx := agentic.WithToolCallContext(context.Background(), agentic.ToolCallContext{
		ID: "call-approved-command", Name: "run_command", Attempt: 1,
	})
	type askResult struct {
		approved bool
		err      error
	}
	result := make(chan askResult, 1)
	go func() {
		approved, err := broker.Ask(ctx, agentic.ToolUse{
			Name: "run_command", Input: map[string]any{"command": "printf hello"},
		})
		result <- askResult{approved: approved, err: err}
	}()

	var request Request
	select {
	case request = <-broker.Requests():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval request")
	}
	if request.Call.ID != "call-approved-command" {
		t.Fatalf("approval call ID = %q, want call-approved-command", request.Call.ID)
	}
	if err := broker.Resolve(request, true); err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-result:
		if outcome.err != nil {
			t.Fatalf("Ask() error = %v", outcome.err)
		}
		if !outcome.approved {
			t.Fatal("Ask() approval = false, want true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval result")
	}
}

func TestAskWithRiskCarriesAssessmentToApprovalRequest(t *testing.T) {
	broker := NewBroker()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := broker.AskWithRisk(ctx, agentic.ToolUse{
			Name: "run_command", Input: map[string]any{"command": "go test ./..."},
		}, "medium", "Build and test commands can execute project code.")
		result <- err
	}()
	select {
	case request := <-broker.Requests():
		if request.RiskLevel != "medium" {
			t.Fatalf("RiskLevel = %q, want medium", request.RiskLevel)
		}
		if request.RiskReason != "Build and test commands can execute project code." {
			t.Fatalf("RiskReason = %q", request.RiskReason)
		}
		if err := broker.Resolve(request, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for risk-aware approval request")
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("AskWithRisk() error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval result")
	}
}

func TestAskDoesNotUseMismatchedToolContext(t *testing.T) {
	broker := NewBroker()
	ctx := agentic.WithToolCallContext(context.Background(), agentic.ToolCallContext{
		ID: "call-another-tool", Name: "read_file", Attempt: 1,
	})
	type askResult struct {
		approved bool
		err      error
	}
	result := make(chan askResult, 1)
	go func() {
		approved, err := broker.Ask(ctx, agentic.ToolUse{Name: "run_command"})
		result <- askResult{approved: approved, err: err}
	}()

	var request Request
	select {
	case request = <-broker.Requests():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval request")
	}
	if request.Call.ID != "" {
		t.Fatalf("mismatched tool context supplied call ID %q", request.Call.ID)
	}
	if err := broker.Resolve(request, false); err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-result:
		if outcome.err != nil {
			t.Fatalf("Ask() error = %v", outcome.err)
		}
		if outcome.approved {
			t.Fatal("Ask() approval = true, want false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval result")
	}
}
