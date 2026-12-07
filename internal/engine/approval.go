package engine

import (
	"context"
	"strings"
)

// approvalResponder is implemented by the runtime host adapter that owns the
// approval broker. The operation manager remains independent of broker internals.
type approvalResponder interface {
	RespondToApproval(ctx context.Context, request ApprovalResponse) error
}

type pendingApprovalCounter interface {
	PendingApprovalCount(operationID string) int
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

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	if m.operations[request.OperationID] == nil {
		m.mu.Unlock()
		return NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	m.mu.Unlock()

	responder, ok := m.executor.(approvalResponder)
	if !ok {
		return NewServiceError(CodeFailedPrecondition, "approval responses are not supported by this operation executor", false, nil)
	}
	if err := responder.RespondToApproval(ctx, request); err != nil {
		return err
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
