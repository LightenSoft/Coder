package headless

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/protocol"
)

const (
	maxControlInFlight        = 16
	maxControlSubscriptions   = 8
	maxControlRequestDuration = 30 * time.Second
	controlEventName          = "operation.event"
	controlStreamClosedName   = "operation.stream.closed"
)

type controlInbound struct {
	message protocol.Message
	err     error
}

type controlProtocolWriter struct {
	mu       sync.Mutex
	output   io.Writer
	sequence uint64
}

func (w *controlProtocolWriter) write(message protocol.Message) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return protocol.WriteMessage(w.output, message)
}

func (w *controlProtocolWriter) writeResponse(id string, result any) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("encode control response: %w", err)
	}
	return w.write(protocol.Response{
		Protocol: protocol.Name,
		Version:  protocol.CurrentVersion,
		Type:     protocol.MessageResponse,
		ID:       id,
		Result:   encoded,
	})
}

func (w *controlProtocolWriter) writeError(id, code, message string, retryable bool) error {
	return w.write(protocol.ErrorMessage{
		Protocol: protocol.Name,
		Version:  protocol.CurrentVersion,
		Type:     protocol.MessageError,
		ID:       id,
		Error: protocol.ErrorBody{
			Code:      code,
			Message:   message,
			Retryable: retryable,
		},
	})
}

func (w *controlProtocolWriter) writeEvent(name string, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode %s event: %w", name, err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sequence == ^uint64(0) {
		return errors.New("protocol event sequence exhausted")
	}
	w.sequence++
	return protocol.WriteMessage(w.output, protocol.Event{
		Protocol: protocol.Name,
		Version:  protocol.CurrentVersion,
		Type:     protocol.MessageEvent,
		Name:     name,
		Sequence: w.sequence,
		Payload:  encoded,
	})
}

type controlSubscription struct {
	id          string
	operationID string
	events      <-chan engine.Event
	ctx         context.Context
	cancel      context.CancelFunc

	mu     sync.Mutex
	reason string
}

func (s *controlSubscription) stop(reason string) {
	s.mu.Lock()
	if s.reason == "" {
		s.reason = reason
	}
	s.mu.Unlock()
	s.cancel()
}

func (s *controlSubscription) stopReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reason == "" {
		return "cancelled"
	}
	return s.reason
}

type controlDispatcher struct {
	ctx     context.Context
	cancel  context.CancelFunc
	service engine.EngineService
	writer  *controlProtocolWriter

	subMu         sync.Mutex
	subscriptions map[string]*controlSubscription
	workers       sync.WaitGroup
}

func newControlDispatcher(
	ctx context.Context,
	cancel context.CancelFunc,
	service engine.EngineService,
	writer *controlProtocolWriter,
) *controlDispatcher {
	return &controlDispatcher{
		ctx:           ctx,
		cancel:        cancel,
		service:       service,
		writer:        writer,
		subscriptions: make(map[string]*controlSubscription),
	}
}

type controlDispatchResult struct {
	value         any
	afterResponse func(sent bool)
}

type controlFailure struct {
	code      string
	message   string
	retryable bool
}

func (d *controlDispatcher) serve(incoming <-chan controlInbound) (runErr error) {
	semaphore := make(chan struct{}, maxControlInFlight)
	var requestMu sync.Mutex
	inFlightIDs := make(map[string]struct{})

	defer func() {
		d.cancelSubscriptions("host_disconnected")
		d.cancel()
		d.workers.Wait()
	}()

	for {
		select {
		case <-d.ctx.Done():
			return nil
		case item := <-incoming:
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					return nil
				}
				return fmt.Errorf("read sidecar control frame: %w", item.err)
			}
			request, ok := item.message.(protocol.Request)
			if !ok {
				return errors.New("sidecar host message must be a request")
			}
			if request.Method == controlCapabilityShutdown {
				if err := requireEmptyParams(request.Params); err != nil {
					if writeErr := d.writer.writeError(request.ID, "invalid_argument", "shutdown does not accept parameters", false); writeErr != nil {
						return writeErr
					}
					continue
				}
				if err := d.writer.writeResponse(request.ID, map[string]bool{"stopping": true}); err != nil {
					return fmt.Errorf("write shutdown response: %w", err)
				}
				d.cancelSubscriptions("shutdown")
				d.cancel()
				return nil
			}

			select {
			case semaphore <- struct{}{}:
			case <-d.ctx.Done():
				return nil
			}

			requestMu.Lock()
			if _, exists := inFlightIDs[request.ID]; exists {
				requestMu.Unlock()
				<-semaphore
				return fmt.Errorf("host reused request ID %q while it was still in flight", request.ID)
			}
			inFlightIDs[request.ID] = struct{}{}
			requestMu.Unlock()

			d.workers.Add(1)
			go func(request protocol.Request) {
				defer d.workers.Done()
				defer func() {
					requestMu.Lock()
					delete(inFlightIDs, request.ID)
					requestMu.Unlock()
					<-semaphore
				}()

				result, failure := d.dispatch(request)
				if failure != nil {
					if err := d.writer.writeError(request.ID, failure.code, failure.message, failure.retryable); err != nil {
						d.cancel()
					}
					return
				}
				if err := d.writer.writeResponse(request.ID, result.value); err != nil {
					if result.afterResponse != nil {
						result.afterResponse(false)
					}
					d.cancel()
					return
				}
				if result.afterResponse != nil {
					result.afterResponse(true)
				}
			}(request)
		}
	}
}

func (d *controlDispatcher) dispatch(request protocol.Request) (controlDispatchResult, *controlFailure) {
	requestCtx, cancel := context.WithTimeout(d.ctx, maxControlRequestDuration)
	defer cancel()
	return d.dispatchWithContext(requestCtx, request)
}

func (d *controlDispatcher) dispatchWithContext(ctx context.Context, request protocol.Request) (controlDispatchResult, *controlFailure) {
	fail := func(code, message string, retryable bool) (controlDispatchResult, *controlFailure) {
		return controlDispatchResult{}, &controlFailure{code: code, message: message, retryable: retryable}
	}
	empty := func() bool {
		return requireEmptyParams(request.Params) == nil
	}

	switch request.Method {
	case controlCapabilityHealth:
		if !empty() {
			return fail("invalid_argument", "health.get does not accept parameters", false)
		}
		value, err := d.service.Health(ctx)
		return engineDispatchResult(value, err)

	case "sessions.list":
		if !empty() {
			return fail("invalid_argument", "sessions.list requires an empty object", false)
		}
		value, err := d.service.ListSessions(ctx)
		return engineDispatchResult(value, err)

	case "sessions.create":
		var params struct {
			Model string `json:"model"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.create parameters are invalid", false)
		}
		value, err := d.service.CreateSession(ctx, engine.CreateSessionRequest{Model: params.Model})
		return engineDispatchResult(value, err)

	case "sessions.resume":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.resume parameters are invalid", false)
		}
		value, err := d.service.ResumeSession(ctx, engine.ResumeSessionRequest{SessionID: params.SessionID})
		return engineDispatchResult(value, err)

	case "sessions.close":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.close parameters are invalid", false)
		}
		if err := d.service.CloseSession(ctx, engine.CloseSessionRequest{SessionID: params.SessionID}); err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: nil}, nil

	case "sessions.recovery.get":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.recovery.get parameters are invalid", false)
		}
		value, err := d.service.GetSessionRecoverySnapshot(ctx, engine.GetSessionRecoverySnapshotRequest{SessionID: params.SessionID})
		return engineDispatchResult(value, err)

	case "sessions.checkpoints.list":
		var params struct {
			SessionID string `json:"session_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.checkpoints.list parameters are invalid", false)
		}
		value, err := d.service.ListSessionCheckpoints(ctx, engine.ListSessionCheckpointsRequest{SessionID: params.SessionID})
		return engineDispatchResult(value, err)

	case "sessions.checkpoints.restore":
		var params struct {
			SessionID               string `json:"session_id"`
			CheckpointID            string `json:"checkpoint_id"`
			ExpectedLastOperationID string `json:"expected_last_operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.checkpoints.restore parameters are invalid", false)
		}
		value, err := d.service.RestoreSessionCheckpoint(ctx, engine.RestoreSessionCheckpointRequest{
			SessionID:               params.SessionID,
			CheckpointID:            params.CheckpointID,
			ExpectedLastOperationID: params.ExpectedLastOperationID,
		})
		return engineDispatchResult(value, err)

	case "sessions.checkpoints.review.acknowledge":
		var params struct {
			SessionID    string `json:"session_id"`
			CheckpointID string `json:"checkpoint_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "sessions.checkpoints.review.acknowledge parameters are invalid", false)
		}
		value, err := d.service.AcknowledgeSessionCheckpointReview(ctx, engine.AcknowledgeSessionCheckpointReviewRequest{
			SessionID:    params.SessionID,
			CheckpointID: params.CheckpointID,
		})
		return engineDispatchResult(value, err)

	case "operations.submit":
		var params struct {
			SessionID          string `json:"session_id"`
			IdempotencyKey     string `json:"idempotency_key"`
			Prompt             string `json:"prompt"`
			RetryOfOperationID string `json:"retry_of_operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "operations.submit parameters are invalid", false)
		}
		value, err := d.service.SubmitOperation(ctx, engine.SubmitOperationRequest{
			SessionID: params.SessionID, IdempotencyKey: params.IdempotencyKey, Prompt: params.Prompt,
			RetryOfOperationID: params.RetryOfOperationID,
		})
		if err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: toWireOperation(value)}, nil

	case "terminal.output.preview":
		var params struct {
			Text string `json:"text"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "terminal output preview parameters are invalid", false)
		}
		value, err := d.service.PreviewTerminalOutput(ctx, engine.PreviewTerminalOutputRequest{Text: params.Text})
		return engineDispatchResult(value, err)

	case "operations.list":
		var params struct {
			SessionID string `json:"session_id,omitempty"`
			Limit     int    `json:"limit,omitempty"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "operations.list parameters are invalid", false)
		}
		value, err := d.service.ListOperations(ctx, engine.ListOperationsRequest{
			SessionID: params.SessionID,
			Limit:     params.Limit,
		})
		if err != nil {
			return engineDispatchResult(nil, err)
		}
		operations := make([]wireOperation, len(value.Operations))
		for index, operation := range value.Operations {
			operations[index] = toWireOperation(operation)
		}
		return controlDispatchResult{value: struct {
			Operations []wireOperation `json:"operations"`
			Truncated  bool            `json:"truncated"`
		}{Operations: operations, Truncated: value.Truncated}}, nil

	case "operations.get":
		var params struct {
			OperationID string `json:"operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "operations.get parameters are invalid", false)
		}
		value, err := d.service.GetOperation(ctx, engine.GetOperationRequest{OperationID: params.OperationID})
		if err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: toWireOperation(value)}, nil

	case "operations.cancel":
		var params struct {
			OperationID string `json:"operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "operations.cancel parameters are invalid", false)
		}
		value, err := d.service.CancelOperation(ctx, engine.CancelOperationRequest{OperationID: params.OperationID})
		if err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: toWireOperation(value)}, nil

	case "operations.reconcile":
		var params struct {
			OperationID string `json:"operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "operations.reconcile parameters are invalid", false)
		}
		value, err := d.service.ReconcileOperation(ctx, engine.ReconcileOperationRequest{OperationID: params.OperationID})
		if err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: toWireOperation(value)}, nil

	case "approvals.list_pending":
		var params struct {
			OperationID string `json:"operation_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "approvals.list_pending parameters are invalid", false)
		}
		value, err := d.service.ListPendingApprovals(ctx, engine.ListPendingApprovalsRequest{OperationID: params.OperationID})
		return engineDispatchResult(value, err)

	case "approvals.respond":
		var params struct {
			ApprovalID  string                  `json:"approval_id"`
			OperationID string                  `json:"operation_id"`
			Decision    engine.ApprovalDecision `json:"decision"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "approvals.respond parameters are invalid", false)
		}
		if err := d.service.RespondToApproval(ctx, engine.ApprovalResponse{
			ApprovalID: params.ApprovalID, OperationID: params.OperationID, Decision: params.Decision,
		}); err != nil {
			return engineDispatchResult(nil, err)
		}
		return controlDispatchResult{value: nil}, nil

	case "planning.get":
		var params engine.GetPlanningSnapshotRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "planning.get parameters are invalid", false)
		}
		value, err := d.service.GetPlanningSnapshot(ctx, params)
		return engineDispatchResult(value, err)

	case "planning.recommendation.decide":
		var params engine.DecideRecommendationRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "planning.recommendation.decide parameters are invalid", false)
		}
		value, err := d.service.DecideRecommendation(ctx, params)
		return engineDispatchResult(value, err)

	case "planning.plan.decide":
		var params engine.DecidePlanApprovalRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "planning.plan.decide parameters are invalid", false)
		}
		value, err := d.service.DecidePlanApproval(ctx, params)
		return engineDispatchResult(value, err)

	case "planning.plan.amend":
		var params engine.AmendPlanRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "planning.plan.amend parameters are invalid", false)
		}
		value, err := d.service.AmendPlan(ctx, params)
		return engineDispatchResult(value, err)

	case "planning.plan.status.set":
		var params engine.SetPlanStatusRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "planning.plan.status.set parameters are invalid", false)
		}
		value, err := d.service.SetPlanStatus(ctx, params)
		return engineDispatchResult(value, err)

	case "models.get":
		if !empty() {
			return fail("invalid_argument", "models.get requires an empty object", false)
		}
		value, err := d.service.GetModelSnapshot(ctx)
		return engineDispatchResult(value, err)

	case "models.select":
		var params engine.SelectModelRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "models.select parameters are invalid", false)
		}
		value, err := d.service.SelectModel(ctx, params)
		return engineDispatchResult(value, err)

	case "usage.report.get":
		var filter engine.UsageReportFilter
		if err := decodeControlParams(request.Params, &filter); err != nil {
			return fail("invalid_argument", "usage.report.get parameters are invalid", false)
		}
		value, err := d.service.GetUsageReport(ctx, filter)
		return engineDispatchResult(value, err)

	case "usage.export.csv":
		var filter engine.UsageReportFilter
		if err := decodeControlParams(request.Params, &filter); err != nil {
			return fail("invalid_argument", "usage.export.csv parameters are invalid", false)
		}
		value, err := d.service.ExportUsageCSV(ctx, filter)
		return engineDispatchResult(value, err)

	case "git.repositories.list":
		var params engine.ListGitRepositoriesRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.repositories.list parameters are invalid", false)
		}
		value, err := d.service.ListGitRepositories(ctx, params)
		return engineDispatchResult(value, err)

	case "git.status.get":
		var params engine.GetGitStatusRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.status.get parameters are invalid", false)
		}
		value, err := d.service.GetGitStatus(ctx, params)
		return engineDispatchResult(value, err)

	case "git.diff.get":
		var params engine.GetGitDiffRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.diff.get parameters are invalid", false)
		}
		value, err := d.service.GetGitDiff(ctx, params)
		return engineDispatchResult(value, err)

	case "git.stage":
		var params engine.MutateGitPathsRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.stage parameters are invalid", false)
		}
		value, err := d.service.StageGitPaths(ctx, params)
		return engineDispatchResult(value, err)

	case "git.unstage":
		var params engine.MutateGitPathsRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.unstage parameters are invalid", false)
		}
		value, err := d.service.UnstageGitPaths(ctx, params)
		return engineDispatchResult(value, err)

	case "git.discard":
		var params engine.DiscardGitChangesRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.discard parameters are invalid", false)
		}
		value, err := d.service.DiscardGitChanges(ctx, params)
		return engineDispatchResult(value, err)

	case "git.commit":
		var params engine.CommitGitChangesRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.commit parameters are invalid", false)
		}
		value, err := d.service.CommitGitChanges(ctx, params)
		return engineDispatchResult(value, err)

	case "git.reset.soft":
		var params engine.ResetSoftGitCommitRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.reset.soft parameters are invalid", false)
		}
		value, err := d.service.ResetSoftGitCommit(ctx, params)
		return engineDispatchResult(value, err)


	case "git.branches.list":
		var params engine.ListGitBranchesRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.branches.list parameters are invalid", false)
		}
		value, err := d.service.ListGitBranches(ctx, params)
		return engineDispatchResult(value, err)

	case "git.branch.create":
		var params engine.CreateGitBranchRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.branch.create parameters are invalid", false)
		}
		value, err := d.service.CreateGitBranch(ctx, params)
		return engineDispatchResult(value, err)

	case "git.branch.switch":
		var params engine.SwitchGitBranchRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.branch.switch parameters are invalid", false)
		}
		value, err := d.service.SwitchGitBranch(ctx, params)
		return engineDispatchResult(value, err)

	case "git.history.list":
		var params engine.ListGitHistoryRequest
		if err := decodeControlParams(request.Params, &params); err != nil {
			return fail("invalid_argument", "git.history.list parameters are invalid", false)
		}
		value, err := d.service.ListGitHistory(ctx, params)
		return engineDispatchResult(value, err)

	case "operations.events.subscribe":
		var params struct {
			OperationID   string  `json:"operation_id"`
			AfterSequence *uint64 `json:"after_sequence"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil || params.OperationID == "" {
			return fail("invalid_argument", "operations.events.subscribe parameters are invalid", false)
		}
		after := uint64(0)
		if params.AfterSequence != nil {
			after = *params.AfterSequence
		}
		subCtx, subCancel := context.WithCancel(d.ctx)
		events, err := d.service.SubscribeOperationEvents(subCtx, engine.SubscribeOperationEventsRequest{
			OperationID: params.OperationID, AfterSequence: after,
		})
		if err != nil {
			subCancel()
			return engineDispatchResult(nil, err)
		}
		id, err := newControlSubscriptionID()
		if err != nil {
			subCancel()
			return fail("internal", "could not create event subscription", false)
		}
		subscription := &controlSubscription{
			id: id, operationID: params.OperationID, events: events, ctx: subCtx, cancel: subCancel,
		}
		d.subMu.Lock()
		if len(d.subscriptions) >= maxControlSubscriptions {
			d.subMu.Unlock()
			subCancel()
			return fail("resource_exhausted", "maximum event subscription count reached", true)
		}
		d.subscriptions[id] = subscription
		d.subMu.Unlock()
		return controlDispatchResult{
			value: map[string]any{
				"subscription_id": id,
				"operation_id":    params.OperationID,
				"after_sequence":  after,
			},
			afterResponse: func(sent bool) {
				if !sent {
					d.removeSubscription(id, "response_failed")
					return
				}
				d.startSubscription(subscription)
			},
		}, nil

	case "operations.events.unsubscribe":
		var params struct {
			SubscriptionID string `json:"subscription_id"`
		}
		if err := decodeControlParams(request.Params, &params); err != nil || params.SubscriptionID == "" {
			return fail("invalid_argument", "operations.events.unsubscribe parameters are invalid", false)
		}
		d.subMu.Lock()
		subscription := d.subscriptions[params.SubscriptionID]
		d.subMu.Unlock()
		if subscription == nil {
			return fail("not_found", "event subscription was not found", false)
		}
		return controlDispatchResult{
			value: nil,
			afterResponse: func(sent bool) {
				if sent {
					subscription.stop("unsubscribed")
				}
			},
		}, nil

	default:
		return fail("method_not_found", "sidecar method is not available", false)
	}
}

func engineDispatchResult(value any, err error) (controlDispatchResult, *controlFailure) {
	if err != nil {
		var serviceErr *engine.ServiceError
		if errors.As(err, &serviceErr) && serviceErr != nil {
			code := string(serviceErr.Code)
			if code == "" {
				code = "internal"
			}
			message := serviceErr.Message
			if message == "" {
				message = serviceErr.Error()
			}
			return controlDispatchResult{}, &controlFailure{
				code: code, message: message, retryable: serviceErr.Retryable,
			}
		}
		return controlDispatchResult{}, &controlFailure{
			code: "internal", message: "engine request failed", retryable: false,
		}
	}
	return controlDispatchResult{value: value}, nil
}

func (d *controlDispatcher) startSubscription(subscription *controlSubscription) {
	d.workers.Add(1)
	go func() {
		defer d.workers.Done()
		reason := "closed"
		for {
			select {
			case <-subscription.ctx.Done():
				reason = subscription.stopReason()
				goto done
			case event, ok := <-subscription.events:
				if !ok {
					reason = "closed"
					goto done
				}
				if err := d.writer.writeEvent(controlEventName, map[string]any{
					"subscription_id": subscription.id,
					"operation_id":    subscription.operationID,
					"event":           event,
				}); err != nil {
					reason = "writer_failed"
					d.cancel()
					goto done
				}
				if event.Type == engine.EventStreamOverflow {
					reason = "overflow"
					goto done
				}
			}
		}
	done:
		if reason != "shutdown" && reason != "host_disconnected" && reason != "writer_failed" {
			_ = d.writer.writeEvent(controlStreamClosedName, map[string]any{
				"subscription_id": subscription.id,
				"operation_id":    subscription.operationID,
				"reason":          reason,
			})
		}
		d.subMu.Lock()
		if current := d.subscriptions[subscription.id]; current == subscription {
			delete(d.subscriptions, subscription.id)
		}
		d.subMu.Unlock()
	}()
}

func (d *controlDispatcher) removeSubscription(id, reason string) {
	d.subMu.Lock()
	subscription := d.subscriptions[id]
	d.subMu.Unlock()
	if subscription != nil {
		subscription.stop(reason)
	}
}

func (d *controlDispatcher) cancelSubscriptions(reason string) {
	d.subMu.Lock()
	subscriptions := make([]*controlSubscription, 0, len(d.subscriptions))
	for _, subscription := range d.subscriptions {
		subscriptions = append(subscriptions, subscription)
	}
	d.subMu.Unlock()
	for _, subscription := range subscriptions {
		subscription.stop(reason)
	}
}

func newControlSubscriptionID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "sub_" + hex.EncodeToString(value), nil
}

func decodeControlParams(raw json.RawMessage, target any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return errors.New("parameters must be a JSON object")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values in parameters")
		}
		return err
	}
	return nil
}

type wireOperation struct {
	EventCursor    uint64                       `json:"event_cursor"`
	ID             string                       `json:"id"`
	SessionID      string                       `json:"session_id"`
	Kind           engine.OperationKind         `json:"kind"`
	State          engine.OperationState        `json:"state"`
	SubmittedAt    time.Time                    `json:"submitted_at"`
	StartedAt      *time.Time                   `json:"started_at,omitempty"`
	UpdatedAt      time.Time                    `json:"updated_at"`
	FinishedAt     *time.Time                   `json:"finished_at,omitempty"`
	Result         *wireOperationResult         `json:"result,omitempty"`
	Failure        *wireServiceError            `json:"failure,omitempty"`
	Reconciliation *wireOperationReconciliation `json:"reconciliation,omitempty"`
}

type wireOperationResult struct {
	FinalMessage string   `json:"final_message"`
	Warnings     []string `json:"warnings,omitempty"`
}

type wireServiceError struct {
	Code      engine.ErrorCode `json:"code"`
	Message   string           `json:"message"`
	Retryable bool             `json:"retryable"`
}

type wireOperationReconciliation struct {
	State              engine.RecoveryState     `json:"state"`
	UncertainToolNames []string                 `json:"uncertain_tool_names,omitempty"`
	Warnings           []string                 `json:"warnings,omitempty"`
	ReconciledAt       time.Time                `json:"reconciled_at"`
	Frontier           *engine.RecoveryFrontier `json:"frontier,omitempty"`
}

func optionalOperationTime(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copy := value
	return &copy
}

func cloneWireRecoveryFrontier(frontier *engine.RecoveryFrontier) *engine.RecoveryFrontier {
	if frontier == nil {
		return nil
	}
	copy := *frontier
	return &copy
}

func toWireOperation(operation engine.Operation) wireOperation {
	value := wireOperation{
		EventCursor: operation.EventCursor,
		ID:          operation.ID, SessionID: operation.SessionID, Kind: operation.Kind,
		State: operation.State, SubmittedAt: operation.SubmittedAt,
		StartedAt: optionalOperationTime(operation.StartedAt), UpdatedAt: operation.UpdatedAt,
		FinishedAt: optionalOperationTime(operation.FinishedAt),
	}
	if operation.Result != nil {
		value.Result = &wireOperationResult{
			FinalMessage: operation.Result.FinalMessage,
			Warnings:     append([]string(nil), operation.Result.Warnings...),
		}
	}
	if operation.Failure != nil {
		value.Failure = &wireServiceError{
			Code: operation.Failure.Code, Message: operation.Failure.Message,
			Retryable: operation.Failure.Retryable,
		}
	}
	if operation.Reconciliation != nil {
		value.Reconciliation = &wireOperationReconciliation{
			State:              operation.Reconciliation.State,
			UncertainToolNames: append([]string(nil), operation.Reconciliation.UncertainToolNames...),
			Warnings:           append([]string(nil), operation.Reconciliation.Warnings...),
			ReconciledAt:       operation.Reconciliation.ReconciledAt,
			Frontier:           cloneWireRecoveryFrontier(operation.Reconciliation.Frontier),
		}
	}
	return value
}
