package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/engine"
)

func TestMapApprovalEventProducesBoundedRedactedEngineDTO(t *testing.T) {
	requestedAt := time.Now().UTC()
	request := approval.Request{
		ID:          "approval-123",
		OperationID: "operation-123",
		SessionID:   "0123456789abcdef01234567",
		Call: agentic.ToolUse{
			ID:   "tool-call-456",
			Name: "run_command",
			Input: map[string]any{
				"command": "deploy --token super-secret",
				"api_key": "private-value",
			},
		},
		RiskLevel:   "high",
		RiskReason:  "The command may change remote infrastructure.",
		State:       approval.RequestStatePending,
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
		strings.Contains(event.Approval.ArgumentsPreview, "super-secret") ||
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

type approvalBridgeJournal struct {
	mu      sync.Mutex
	records []json.RawMessage
}

func (j *approvalBridgeJournal) LoadOperationRecords() ([]json.RawMessage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	records := make([]json.RawMessage, len(j.records))
	for i, record := range j.records {
		records[i] = append(json.RawMessage(nil), record...)
	}
	return records, nil
}

func (j *approvalBridgeJournal) AppendOperationRecord(_ string, record json.RawMessage) error {
	if !json.Valid(record) {
		return errors.New("invalid operation journal record")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.records = append(j.records, append(json.RawMessage(nil), record...))
	return nil
}

type approvalBridgeTestExecutor struct {
	broker  *approval.Broker
	started chan struct{}
	once    sync.Once
}

func (e *approvalBridgeTestExecutor) ExecuteOperation(
	ctx context.Context,
	_ engine.Operation,
	_ string,
	_ func(engine.Event),
) (engine.OperationResult, error) {
	e.once.Do(func() { close(e.started) })
	approved, err := e.broker.AskWithRisk(ctx, agentic.ToolUse{
		Name:  "run_command",
		Input: map[string]any{"command": "go test ./...", "api_key": "should-be-redacted"},
	}, "medium", "Execution needs explicit approval.")
	if err != nil {
		return engine.OperationResult{}, err
	}
	if !approved {
		return engine.OperationResult{}, errors.New("command rejected")
	}
	return engine.OperationResult{FinalMessage: "command approved"}, nil
}

func TestApprovalBridgeSurvivesHostDisconnectAndResolvesThroughEngineService(t *testing.T) {
	broker := approval.NewBroker()
	inner := &approvalBridgeTestExecutor{broker: broker, started: make(chan struct{})}
	bridge := &approvalBridgeExecutor{inner: inner, broker: broker}
	manager, err := engine.NewOperationManager(context.Background(), &approvalBridgeJournal{}, bridge, engine.OperationManagerOptions{
		EventBufferSize: 1,
	})
	if err != nil {
		t.Fatalf("NewOperationManager() error = %v", err)
	}
	bridge.manager = manager
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Errorf("OperationManager.Close() error = %v", err)
		}
	})

	operation, err := manager.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      "0123456789abcdef01234567",
		IdempotencyKey: "approval-reconnect",
		Prompt:         "run a command requiring approval",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	select {
	case <-inner.started:
	case <-time.After(2 * time.Second):
		t.Fatal("operation executor did not start")
	}

	waitUntil := time.Now().Add(2 * time.Second)
	for broker.PendingCount(operation.ID) == 0 && time.Now().Before(waitUntil) {
		time.Sleep(time.Millisecond)
	}
	if broker.PendingCount(operation.ID) != 1 {
		t.Fatal("expected one pending approval")
	}

	// The broker records the request before the bridge goroutine publishes the
	// corresponding operation event. Wait for the authoritative state transition.
	var snapshot engine.Operation
	for time.Now().Before(waitUntil) {
		snapshot, err = manager.GetOperation(context.Background(), engine.GetOperationRequest{OperationID: operation.ID})
		if err == nil && snapshot.State == engine.OperationStateAwaitingApproval {
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	if err != nil {
		t.Fatalf("GetOperation() error = %v", err)
	}
	if snapshot.State != engine.OperationStateAwaitingApproval {
		t.Fatalf("operation state = %q, want awaiting_approval", snapshot.State)
	}

	// The original host was disconnected long enough for the bounded event
	// replay window to expire. The replacement host must use the authoritative
	// pending-approval query rather than guessing from a stale event cursor.
	_, err = manager.SubscribeOperationEvents(context.Background(), engine.SubscribeOperationEventsRequest{
		OperationID: operation.ID,
	})
	if !engine.IsCode(err, engine.CodeCursorExpired) {
		t.Fatalf("SubscribeOperationEvents() error = %v, want cursor_expired", err)
	}
	approvals, err := manager.ListPendingApprovals(context.Background(), engine.ListPendingApprovalsRequest{
		OperationID: operation.ID,
	})
	if err != nil {
		t.Fatalf("ListPendingApprovals() error = %v", err)
	}
	if len(approvals) != 1 || approvals[0].State != engine.ApprovalStatePending {
		t.Fatalf("pending approvals = %#v, want one pending approval", approvals)
	}
	if strings.Contains(approvals[0].ArgumentsPreview, "should-be-redacted") {
		t.Fatalf("approval preview leaked secret value: %s", approvals[0].ArgumentsPreview)
	}

	if err := manager.RespondToApproval(context.Background(), engine.ApprovalResponse{
		ApprovalID:  approvals[0].ID,
		OperationID: operation.ID,
		Decision:    engine.ApprovalDecisionApprove,
	}); err != nil {
		t.Fatalf("RespondToApproval() error = %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, getErr := manager.GetOperation(context.Background(), engine.GetOperationRequest{OperationID: operation.ID})
		if getErr == nil && snapshot.State.IsTerminal() {
			if snapshot.State != engine.OperationStateSucceeded {
				t.Fatalf("operation state = %q, want succeeded", snapshot.State)
			}
			return
		}
		time.Sleep(time.Millisecond * 5)
	}
	snapshot, getErr := manager.GetOperation(context.Background(), engine.GetOperationRequest{OperationID: operation.ID})
	t.Fatalf("timed out awaiting operation completion; snapshot=%#v err=%v", snapshot, getErr)
}
