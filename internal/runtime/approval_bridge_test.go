package runtime

import (
	"strings"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/engine"
)

func TestMapApprovalEventProducesBoundedRedactedEngineDTO(t *testing.T) {
	requestedAt := time.Now().UTC()
	request := approval.Request{
		ID: "approval-123",
		OperationID: "operation-123",
		SessionID: "0123456789abcdef01234567",
		Call: agentic.ToolUse{
			ID: "tool-call-456",
			Name: "run_command",
			Input: map[string]any{
				"command": "deploy --token super-secret",
				"api_key": "private-value",
			},
		},
		RiskLevel: "high",
		RiskReason: "The command may change remote infrastructure.",
		State: approval.RequestStatePending,
		RequestedAt: requestedAt,
	}
	event, ok := mapApprovalEvent(approval.Event{Type: approval.EventRequested, Request: request})
	if !ok {
		t.Fatal("mapApprovalEvent() rejected a valid request")
	}
	if event.Type != engine.EventApprovalRequested {
		t.Fatalf("event type = %q, want %q", event.Type, engine.EventApprovalRequested)
	}
	if event.OperationID != request.OperationID || event.SessionID != request.SessionID {
		t.Fatalf("event scope = (%q, %q)", event.OperationID, event.SessionID)
	}
	if event.Approval == nil {
		t.Fatal("approval DTO is missing")
	}
	if event.Approval.ID != request.ID || event.Approval.ToolCallID != request.Call.ID {
		t.Fatalf("approval identity = %#v", event.Approval)
	}
	if event.Approval.State != engine.ApprovalStatePending || !event.Approval.RequestedAt.Equal(requestedAt) {
		t.Fatalf("approval pending state/timestamp = %#v", event.Approval)
	}
	if strings.Contains(event.Approval.ArgumentsPreview, "private-value") ||
		!strings.Contains(event.Approval.ArgumentsPreview, "[REDACTED]") {
		t.Fatalf("approval arguments were not redacted: %s", event.Approval.ArgumentsPreview)
	}
	if event.Approval.RiskLevel != request.RiskLevel || event.Approval.RiskReason != request.RiskReason {
		t.Fatalf("risk metadata was not preserved: %#v", event.Approval)
	}
}

func TestMapApprovalResolvedEventUsesResolvedStateAndTime(t *testing.T) {
	resolvedAt := time.Now().UTC()
	request := approval.Request{
		ID: "approval-123", OperationID: "operation-123",
		State: approval.RequestStateRejected, RequestedAt: resolvedAt.Add(-time.Second),
		ResolvedAt: resolvedAt,
	}
	event, ok := mapApprovalEvent(approval.Event{Type: approval.EventResolved, Request: request})
	if !ok {
		t.Fatal("mapApprovalEvent() rejected a valid resolution")
	}
	if event.Type != engine.EventApprovalResolved || event.Approval == nil {
		t.Fatalf("mapped event = %#v", event)
	}
	if event.Approval.State != engine.ApprovalStateRejected || !event.OccurredAt.Equal(resolvedAt) {
		t.Fatalf("resolved state/timestamp = %#v, occurred_at=%s", event.Approval, event.OccurredAt)
	}
}

func TestMapApprovalEventRejectsUnknownRequestStates(t *testing.T) {
	request := approval.Request{ID: "approval-123", OperationID: "operation-123", State: approval.RequestStatePending}
	if _, ok := mapApprovalEvent(approval.Event{Type: approval.EventResolved, Request: request}); ok {
		t.Fatal("mapApprovalEvent() accepted a pending request as resolved")
	}
}
