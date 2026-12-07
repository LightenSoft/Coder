package runtime

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/engine"
)

const approvalObserverBufferSize = 128

var commandSecretFlagPattern = regexp.MustCompile(
	`(?i)(--?(?:api[-_]?key|access[-_]?token|refresh[-_]?token|token|password|secret|authorization)(?:=|\s+))(?:"[^"]*"|'[^']*'|[^\s,"';&]+)`,
)

// approvalBridgeExecutor preserves the agent executor while adapting the
// approval broker to engine-owned events and explicit host responses.
type approvalBridgeExecutor struct {
	inner   engine.OperationExecutor
	broker  *approval.Broker
	manager *engine.OperationManager
}

func (x *approvalBridgeExecutor) ExecuteOperation(
	ctx context.Context,
	operation engine.Operation,
	prompt string,
	emit func(engine.Event),
) (engine.OperationResult, error) {
	if x.inner == nil || x.broker == nil {
		return engine.OperationResult{}, fmt.Errorf("approval bridge is not fully configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	events, unsubscribe, err := x.broker.Subscribe(operation.ID, approvalObserverBufferSize)
	if err != nil {
		return engine.OperationResult{}, fmt.Errorf("subscribe to operation approvals: %w", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for event := range events {
			switch event.Type {
			case approval.EventRequested, approval.EventResolved:
				mapped, ok := mapApprovalEvent(event)
				if !ok {
					continue
				}
				if x.manager == nil {
					if event.Type == approval.EventRequested {
						_ = x.broker.ResolveByID(context.Background(), event.Request.ID, operation.ID, false)
					}
					continue
				}
				if publishErr := x.manager.PublishApprovalEvent(mapped); publishErr != nil &&
					event.Type == approval.EventRequested {
					// Never leave a tool waiting when the engine cannot durably
					// publish the approval request to its host.
					_ = x.broker.ResolveByID(context.Background(), event.Request.ID, operation.ID, false)
				}
			case approval.EventGap:
				emit(engine.Event{
					OperationID: operation.ID,
					SessionID:   operation.SessionID,
					Type:        engine.EventObservationGap,
					Progress: &engine.ExecutionProgress{
						Phase:   engine.ProgressActivityGap,
						Message: "Approval notifications were interrupted; refresh the operation before responding.",
					},
				})
			}
		}
	}()

	scopedContext := approval.WithOperationScope(ctx, operation.ID, operation.SessionID)
	result, runErr := x.inner.ExecuteOperation(scopedContext, operation, prompt, emit)
	unsubscribe()
	<-done
	return result, runErr
}

func (x *approvalBridgeExecutor) RespondToApproval(ctx context.Context, request engine.ApprovalResponse, allowPending bool) error {
	if x.broker == nil {
		return engine.NewServiceError(engine.CodeUnavailable, "approval broker is unavailable", true, nil)
	}
	approved := request.Decision == engine.ApprovalDecisionApprove
	err := x.broker.ResolveByIDWithPolicy(ctx, request.ApprovalID, request.OperationID, approved, allowPending)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, approval.ErrNotFound):
		return engine.NewServiceError(engine.CodeNotFound, "approval request was not found", false, err)
	case errors.Is(err, approval.ErrOperationMismatch):
		return engine.NewServiceError(engine.CodePermissionDenied, "approval request does not belong to the specified operation", false, err)
	case errors.Is(err, approval.ErrConflict):
		return engine.NewServiceError(engine.CodeConflict, "approval request is no longer pending or has a different decision", false, err)
	case errors.Is(err, approval.ErrOperationInactive):
		return engine.NewServiceError(engine.CodeFailedPrecondition, "operation no longer accepts approval decisions", false, err)
	case errors.Is(err, context.Canceled):
		return engine.NewServiceError(engine.CodeCancelled, "approval response was cancelled", false, err)
	case errors.Is(err, context.DeadlineExceeded):
		return engine.NewServiceError(engine.CodeDeadlineExceeded, "approval response deadline exceeded", true, err)
	default:
		return engine.NewServiceError(engine.CodeInternal, "could not resolve approval request", false, err)
	}
}

func (x *approvalBridgeExecutor) PendingApprovalCount(operationID string) int {
	if x.broker == nil {
		return 0
	}
	return x.broker.PendingCount(operationID)
}

// ListPendingApprovals projects the broker's authoritative current state into
// engine-owned DTOs, allowing hosts to recover even when event replay expires.
func (x *approvalBridgeExecutor) ListPendingApprovals(ctx context.Context, operationID string) ([]engine.Approval, error) {
	if x.broker == nil {
		return nil, engine.NewServiceError(engine.CodeUnavailable, "approval broker is unavailable", true, nil)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	requests := x.broker.PendingRequests(operationID)
	approvals := make([]engine.Approval, 0, len(requests))
	for _, request := range requests {
		event, ok := mapApprovalEvent(approval.Event{Type: approval.EventRequested, Request: request})
		if !ok || event.Approval == nil {
			continue
		}
		approvals = append(approvals, *event.Approval)
	}
	return approvals, nil
}

func mapApprovalEvent(value approval.Event) (engine.Event, bool) {
	request := value.Request
	state := engine.ApprovalStatePending
	eventType := engine.EventApprovalRequested
	occurredAt := request.RequestedAt

	switch value.Type {
	case approval.EventRequested:
		if request.State != approval.RequestStatePending {
			return engine.Event{}, false
		}
	case approval.EventResolved:
		switch request.State {
		case approval.RequestStateApproved:
			state = engine.ApprovalStateApproved
		case approval.RequestStateRejected:
			state = engine.ApprovalStateRejected
		default:
			return engine.Event{}, false
		}
		eventType = engine.EventApprovalResolved
		occurredAt = request.ResolvedAt
	default:
		return engine.Event{}, false
	}

	arguments := formatApprovalArguments(request.Call.Input)
	preview, _, _ := activityevents.FormatOutputPreview(arguments, 4*1024)
	approvalDTO := &engine.Approval{
		ID:               request.ID,
		OperationID:      request.OperationID,
		ToolCallID:       request.Call.ID,
		ToolName:         request.Call.Name,
		ArgumentsPreview: preview,
		RiskLevel:        request.RiskLevel,
		RiskReason:       activityevents.FormatText(request.RiskReason),
		State:            state,
		RequestedAt:      request.RequestedAt,
		ResolvedAt:       request.ResolvedAt,
	}
	return engine.Event{
		OperationID: request.OperationID,
		SessionID:   request.SessionID,
		Type:        eventType,
		OccurredAt:  occurredAt,
		Approval:    approvalDTO,
	}, true
}

// formatApprovalArguments redacts both structured credential fields and
// credential values commonly passed as command-line flags.
func formatApprovalArguments(value any) string {
	preview := activityevents.FormatPayload(value)
	return commandSecretFlagPattern.ReplaceAllString(preview, "$1[REDACTED]")
}
