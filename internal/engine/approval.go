package engine

import (
	"context"
	"strings"
)

// approvalResponder is implemented by the runtime host adapter that owns the
// approval broker. The operation manager remains independent of broker internals.
type approvalResponder interface {
	RespondToApproval(ctx context.Context, request ApprovalResponse, allowPending bool) error
}

type pendingApprovalCounter interface {
	PendingApprovalCount(operationID string) int
}

type pendingApprovalLister interface {
	ListPendingApprovals(ctx context.Context, operationID string) ([]Approval, error)
}

// ListPendingApprovals returns the operation's current pending approval
// snapshots. Unlike event replay, this query remains authoritative after the
// bounded event history has expired.
func (m *OperationManager) ListPendingApprovals(ctx context.Context, request ListPendingApprovalsRequest) ([]Approval, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, contextServiceError(err)
	}
	request.OperationID = strings.TrimSpace(request.OperationID)
	if err := validateOperationID(request.OperationID); err != nil {
		return nil, invalidArgument(err.Error())
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[request.OperationID]
	if entry == nil {
		m.mu.Unlock()
		return nil, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if entry.operation.State.IsTerminal() || hasSuccessfulReconciliation(entry.operation) {
		m.mu.Unlock()
		return []Approval{}, nil
	}
	m.mu.Unlock()

	lister, ok := m.executor.(pendingApprovalLister)
	if !ok {
		return nil, NewServiceError(CodeFailedPrecondition, "pending approval queries are not supported by this operation executor", false, nil)
	}
	approvals, err := lister.ListPendingApprovals(ctx, request.OperationID)
	if err != nil {
		return nil, serviceErrorFrom(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, contextServiceError(err)
	}
	return approvals, nil
}

// RespondToApproval resolves one pending approval through the operation's
// executor adapter. The broker performs the authoritative ID, ownership,
// pending-state, and idempotency checks.
func (m *OperationManager) RespondToApproval(ctx context.Context, request ApprovalResponse) error {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return contextServiceError(err)
	}
	request.ApprovalID = strings.TrimSpace(request.ApprovalID)
	if request.ApprovalID == "" || len(request.ApprovalID) > 128 {
		return invalidArgument("approval ID must be non-empty and no longer than 128 characters")
	}
	if err := validateOperationID(request.OperationID); err != nil {
		return invalidArgument(err.Error())
	}
	if request.Decision != ApprovalDecisionApprove && request.Decision != ApprovalDecisionReject {
		return invalidArgument("approval decision must be approve or reject")
	}

	responder, ok := m.executor.(approvalResponder)
	if !ok {
		return NewServiceError(CodeFailedPrecondition, "approval responses are not supported by this operation executor", false, nil)
	}

	// Keep the manager lock while the broker resolves the request. This
	// serializes a new approval decision against CancelOperation, terminal
	// completion, and restart reconciliation.
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[request.OperationID]
	if entry == nil {
		m.mu.Unlock()
		return NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	allowPending := entry.operation.State == OperationStateRunning ||
		entry.operation.State == OperationStateAwaitingApproval
	err := responder.RespondToApproval(ctx, request, allowPending)
	m.mu.Unlock()
	if err != nil {
		return serviceErrorFrom(err)
	}
	return nil
}

// PublishApprovalEvent serializes approval notifications with operation state
// transitions. It is called by the runtime adapter after the broker publishes a
// request or records a decision.
func (m *OperationManager) PublishApprovalEvent(event Event) error {
	if event.Type != EventApprovalRequested && event.Type != EventApprovalResolved {
		return invalidArgument("event is not an approval event")
	}
	if event.Approval == nil {
		return invalidArgument("approval event payload is required")
	}
	if err := validateOperationID(event.OperationID); err != nil {
		return invalidArgument(err.Error())
	}
	if event.Approval.ID == "" || event.Approval.OperationID != event.OperationID {
		return NewServiceError(CodePermissionDenied, "approval does not belong to the specified operation", false, nil)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[event.OperationID]
	if entry == nil {
		return NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if event.SessionID != "" && event.SessionID != entry.operation.SessionID {
		return NewServiceError(CodePermissionDenied, "approval event does not belong to the operation session", false, nil)
	}
	if entry.operation.State.IsTerminal() ||
		entry.operation.State == OperationStateCancelling ||
		entry.operation.State == OperationStateNeedsReconciliation ||
		entry.operation.State == OperationStateInterrupted {
		return NewServiceError(CodeFailedPrecondition, "operation cannot accept approval changes in its current state", false, nil)
	}

	var nextState OperationState
	switch event.Type {
	case EventApprovalRequested:
		if event.Approval.State != ApprovalStatePending {
			return invalidArgument("approval request must be pending")
		}
		if entry.operation.State != OperationStateRunning && entry.operation.State != OperationStateAwaitingApproval {
			return NewServiceError(CodeFailedPrecondition, "operation is not running", false, nil)
		}
		nextState = OperationStateAwaitingApproval
	case EventApprovalResolved:
		if event.Approval.State != ApprovalStateApproved && event.Approval.State != ApprovalStateRejected {
			return invalidArgument("resolved approval must be approved or rejected")
		}
		if entry.operation.State != OperationStateRunning && entry.operation.State != OperationStateAwaitingApproval {
			return NewServiceError(CodeFailedPrecondition, "operation is not awaiting an approval", false, nil)
		}
		pending := 0
		if counter, ok := m.executor.(pendingApprovalCounter); ok {
			pending = counter.PendingApprovalCount(event.OperationID)
		}
		if pending == 0 {
			nextState = OperationStateRunning
		} else {
			nextState = OperationStateAwaitingApproval
		}
	}

	if entry.operation.State != nextState {
		previous := cloneOperation(entry.operation)
		entry.operation.State = nextState
		entry.operation.UpdatedAt = m.clock()
		if err := m.persistLocked(entry); err != nil {
			entry.operation = previous
			return NewServiceError(CodeUnavailable, "could not persist approval operation state", true, err)
		}
		m.publishLocked(entry, Event{
			Type:      EventOperationUpdated,
			Operation: operationEventSnapshot(entry.operation),
		})
	}

	m.publishLocked(entry, event)
	return nil
}
