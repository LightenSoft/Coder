package engine

import (
	"context"
	"sync"
	"testing"
	"time"
)

type approvalTestExecutor struct {
	entered      chan struct{}
	once         sync.Once
	mu           sync.Mutex
	pending      int
	calls        []ApprovalResponse
	err          error
	approvals    []Approval
	allowPending []bool
}

func newApprovalTestExecutor() *approvalTestExecutor {
	return &approvalTestExecutor{entered: make(chan struct{})}
}

func (e *approvalTestExecutor) ExecuteOperation(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
	e.once.Do(func() { close(e.entered) })
	<-ctx.Done()
	return OperationResult{}, ctx.Err()
}

func (e *approvalTestExecutor) RespondToApproval(_ context.Context, request ApprovalResponse, allowPending bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls = append(e.calls, request)
	e.allowPending = append(e.allowPending, allowPending)
	if !allowPending {
		return NewServiceError(CodeFailedPrecondition, "operation no longer accepts approval decisions", false, nil)
	}
	return e.err
}

func (e *approvalTestExecutor) PendingApprovalCount(string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.pending
}

func (e *approvalTestExecutor) ListPendingApprovals(ctx context.Context, _ string) ([]Approval, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Approval(nil), e.approvals...), nil
}

func TestOperationManagerBridgesApprovalStateAndResponses(t *testing.T) {
	executor := newApprovalTestExecutor()
	manager := testManager(t, &memoryOperationJournal{}, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "approval-bridge", Prompt: "run a command",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	select {
	case <-executor.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("operation executor did not start")
	}

	requestedAt := time.Now().UTC()
	approval := &Approval{
		ID: "approval-id-1", OperationID: operation.ID, ToolCallID: "tool-call-1",
		ToolName: "run_command", State: ApprovalStatePending, RequestedAt: requestedAt,
	}
	if err := manager.PublishApprovalEvent(Event{
		OperationID: operation.ID, SessionID: testSessionID,
		Type: EventApprovalRequested, Approval: approval,
	}); err != nil {
		t.Fatalf("PublishApprovalEvent(requested) error = %v", err)
	}
	waitForOperationState(t, manager, operation.ID, OperationStateAwaitingApproval)

	response := ApprovalResponse{
		ApprovalID: approval.ID, OperationID: operation.ID, Decision: ApprovalDecisionApprove,
	}
	if err := manager.RespondToApproval(context.Background(), response); err != nil {
		t.Fatalf("RespondToApproval() error = %v", err)
	}
	executor.mu.Lock()
	if len(executor.calls) != 1 || executor.calls[0] != response {
		t.Fatalf("approval responses = %#v, want %#v", executor.calls, []ApprovalResponse{response})
	}
	executor.pending = 0
	executor.mu.Unlock()

	approval.State = ApprovalStateApproved
	approval.ResolvedAt = time.Now().UTC()
	if err := manager.PublishApprovalEvent(Event{
		OperationID: operation.ID, SessionID: testSessionID,
		Type: EventApprovalResolved, Approval: approval,
	}); err != nil {
		t.Fatalf("PublishApprovalEvent(resolved) error = %v", err)
	}
	waitForOperationState(t, manager, operation.ID, OperationStateRunning)
}

func TestOperationManagerRejectsInvalidApprovalResponses(t *testing.T) {
	executor := newApprovalTestExecutor()
	manager := testManager(t, &memoryOperationJournal{}, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "approval-invalid", Prompt: "wait",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	select {
	case <-executor.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("operation executor did not start")
	}

	if err := manager.RespondToApproval(context.Background(), ApprovalResponse{
		ApprovalID: "approval-id", OperationID: operation.ID, Decision: ApprovalDecision("yes"),
	}); !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("invalid decision error = %v, want invalid_argument", err)
	}
	if err := manager.RespondToApproval(context.Background(), ApprovalResponse{
		ApprovalID: "approval-id", OperationID: "unknown-operation", Decision: ApprovalDecisionApprove,
	}); !IsCode(err, CodeNotFound) {
		t.Fatalf("unknown operation error = %v, want not_found", err)
	}

	approval := &Approval{
		ID: "approval-id", OperationID: "another-operation", State: ApprovalStatePending,
	}
	if err := manager.PublishApprovalEvent(Event{
		OperationID: operation.ID, Type: EventApprovalRequested, Approval: approval,
	}); !IsCode(err, CodePermissionDenied) {
		t.Fatalf("mismatched approval owner error = %v, want permission_denied", err)
	}
}

func TestOperationManagerListsPendingApprovalsFromExecutor(t *testing.T) {
	executor := newApprovalTestExecutor()
	executor.approvals = []Approval{
		{ID: "approval-1", OperationID: "operation", State: ApprovalStatePending},
		{ID: "approval-2", OperationID: "operation", State: ApprovalStatePending},
	}
	manager := testManager(t, &memoryOperationJournal{}, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "approval-list", Prompt: "wait for approval",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	select {
	case <-executor.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("operation executor did not start")
	}

	approvals, err := manager.ListPendingApprovals(context.Background(), ListPendingApprovalsRequest{
		OperationID: operation.ID,
	})
	if err != nil {
		t.Fatalf("ListPendingApprovals() error = %v", err)
	}
	if len(approvals) != 2 || approvals[0].ID != "approval-1" || approvals[1].ID != "approval-2" {
		t.Fatalf("pending approvals = %#v", approvals)
	}

	if _, err := manager.ListPendingApprovals(context.Background(), ListPendingApprovalsRequest{
		OperationID: "unknown-operation",
	}); !IsCode(err, CodeNotFound) {
		t.Fatalf("unknown operation error = %v, want not_found", err)
	}
}

func TestOperationManagerDisallowsNewApprovalAfterCancellation(t *testing.T) {
	executor := newApprovalTestExecutor()
	manager := testManager(t, &memoryOperationJournal{}, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "approval-after-cancel", Prompt: "wait for approval",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	select {
	case <-executor.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("operation executor did not start")
	}

	if _, err := manager.CancelOperation(context.Background(), CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
	if err := manager.RespondToApproval(context.Background(), ApprovalResponse{
		ApprovalID: "approval-id", OperationID: operation.ID, Decision: ApprovalDecisionApprove,
	}); !IsCode(err, CodeFailedPrecondition) {
		t.Fatalf("late approval error = %v, want failed_precondition", err)
	}

	executor.mu.Lock()
	defer executor.mu.Unlock()
	if len(executor.allowPending) != 1 || executor.allowPending[0] {
		t.Fatalf("approval pending policy = %v, want [false]", executor.allowPending)
	}
}
