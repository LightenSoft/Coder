package approval

import (
	"context"
	"errors"
	"sync"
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

func TestApprovalRequestHasStableOperationScopeAndObserverEvents(t *testing.T) {
	broker := NewBroker()
	operationID := "operation-approval-123"
	sessionID := "0123456789abcdef01234567"
	events, unsubscribe, err := broker.Subscribe(operationID, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	ctx := WithOperationScope(context.Background(), operationID, sessionID)
	type askResult struct {
		approved bool
		err      error
	}
	result := make(chan askResult, 1)
	go func() {
		approved, askErr := broker.AskWithRisk(ctx, agentic.ToolUse{
			Name:  "run_command",
			Input: map[string]any{"command": "go test ./...", "api_key": "must-not-be-forwarded"},
		}, "medium", "Build and test commands can execute project code.")
		result <- askResult{approved: approved, err: askErr}
	}()

	var requested Event
	select {
	case requested = <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval request event")
	}
	if requested.Type != EventRequested {
		t.Fatalf("event type = %q, want %q", requested.Type, EventRequested)
	}
	if requested.Request.ID == "" {
		t.Fatal("approval request has no stable ID")
	}
	if requested.Request.OperationID != operationID || requested.Request.SessionID != sessionID {
		t.Fatalf("approval scope = (%q, %q), want (%q, %q)",
			requested.Request.OperationID, requested.Request.SessionID, operationID, sessionID)
	}
	if requested.Request.State != RequestStatePending {
		t.Fatalf("request state = %q, want pending", requested.Request.State)
	}
	if requested.Request.RequestedAt.IsZero() {
		t.Fatal("approval request timestamp is missing")
	}
	if broker.PendingCount(operationID) != 1 {
		t.Fatalf("pending count = %d, want 1", broker.PendingCount(operationID))
	}

	if err := broker.ResolveByID(ctx, requested.Request.ID, operationID, true); err != nil {
		t.Fatalf("ResolveByID() error = %v", err)
	}
	select {
	case resolved := <-events:
		if resolved.Type != EventResolved || resolved.Request.State != RequestStateApproved {
			t.Fatalf("resolved event = %#v", resolved)
		}
		if resolved.Request.ResolvedAt.IsZero() {
			t.Fatal("resolved timestamp is missing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval resolution event")
	}
	if broker.PendingCount(operationID) != 0 {
		t.Fatalf("pending count after resolution = %d, want 0", broker.PendingCount(operationID))
	}

	select {
	case outcome := <-result:
		if outcome.err != nil || !outcome.approved {
			t.Fatalf("AskWithRisk() = (%v, %v), want (true, nil)", outcome.approved, outcome.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tool approval result")
	}
}

func TestResolveByIDIsIdempotentAndValidatesOwnership(t *testing.T) {
	broker := NewBroker()
	ctx := WithOperationScope(context.Background(), "operation-owner", "0123456789abcdef01234567")
	result := make(chan error, 1)
	go func() {
		_, err := broker.Ask(ctx, agentic.ToolUse{Name: "ssh_exec"})
		result <- err
	}()

	var request Event
	events, unsubscribe, err := broker.Subscribe("operation-owner", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()
	select {
	case request = <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pending approval")
	}

	if err := broker.ResolveByID(context.Background(), request.Request.ID, "another-operation", true); !errors.Is(err, ErrOperationMismatch) {
		t.Fatalf("wrong-operation error = %v, want ErrOperationMismatch", err)
	}
	if err := broker.ResolveByID(context.Background(), request.Request.ID, "operation-owner", true); err != nil {
		t.Fatalf("first decision error = %v", err)
	}
	if err := broker.ResolveByID(context.Background(), request.Request.ID, "operation-owner", true); err != nil {
		t.Fatalf("repeated identical decision error = %v", err)
	}
	if err := broker.ResolveByID(context.Background(), request.Request.ID, "operation-owner", false); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting decision error = %v, want ErrConflict", err)
	}
	if err := broker.ResolveByID(context.Background(), "unknown-approval", "operation-owner", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown request error = %v, want ErrNotFound", err)
	}
	if err := <-result; err != nil {
		t.Fatalf("Ask() error = %v", err)
	}
}

func TestSubscribeReplaysPendingApprovalAfterHostReconnect(t *testing.T) {
	broker := NewBroker()
	ctx := WithOperationScope(context.Background(), "operation-reconnect", "0123456789abcdef01234567")
	result := make(chan error, 1)
	go func() {
		_, err := broker.Ask(ctx, agentic.ToolUse{Name: "write_file"})
		result <- err
	}()

	// Wait until the broker has registered the request, without requiring a
	// host subscription to be present when the request is first created.
	deadline := time.Now().Add(2 * time.Second)
	for broker.PendingCount("operation-reconnect") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	events, unsubscribe, err := broker.Subscribe("operation-reconnect", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	select {
	case event := <-events:
		if event.Type != EventRequested || event.Request.State != RequestStatePending {
			t.Fatalf("replayed event = %#v", event)
		}
		if err := broker.ResolveByID(context.Background(), event.Request.ID, "operation-reconnect", false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out replaying pending approval")
	}
	if err := <-result; err != nil {
		t.Fatalf("Ask() error = %v", err)
	}
}

func TestHeadlessApprovalDoesNotBlockOnLegacyTUIChannel(t *testing.T) {
	broker := NewBroker()
	ctx, cancel := context.WithCancel(WithOperationScope(context.Background(), "operation-headless", "0123456789abcdef01234567"))
	defer cancel()

	events, unsubscribe, err := broker.Subscribe("operation-headless", 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	result := make(chan error, 1)
	go func() {
		_, askErr := broker.Ask(ctx, agentic.ToolUse{Name: "run_command"})
		result <- askErr
	}()
	select {
	case event := <-events:
		if event.Type != EventRequested {
			t.Fatalf("event type = %q, want requested", event.Type)
		}
		if err := broker.ResolveByID(context.Background(), event.Request.ID, "operation-headless", true); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("headless approval request blocked before being observed")
	}
	if err := <-result; err != nil {
		t.Fatalf("Ask() error = %v", err)
	}
}

func TestResolveByIDConcurrentOppositeDecisionsHaveSingleWinner(t *testing.T) {
	broker := NewBroker()
	operationID := "operation-race"
	ctx := WithOperationScope(context.Background(), operationID, "0123456789abcdef01234567")
	events, unsubscribe, err := broker.Subscribe(operationID, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	result := make(chan error, 1)
	go func() {
		_, askErr := broker.Ask(ctx, agentic.ToolUse{Name: "write_file"})
		result <- askErr
	}()

	var request Event
	select {
	case request = <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pending approval")
	}

	type decisionResult struct {
		approved bool
		err      error
	}
	decisions := make(chan decisionResult, 2)
	var wg sync.WaitGroup
	for _, approved := range []bool{true, false} {
		wg.Add(1)
		go func(approved bool) {
			defer wg.Done()
			decisions <- decisionResult{
				approved: approved,
				err:      broker.ResolveByID(context.Background(), request.Request.ID, operationID, approved),
			}
		}(approved)
	}
	wg.Wait()
	close(decisions)

	successes := 0
	conflicts := 0
	winner := false
	for decision := range decisions {
		switch {
		case decision.err == nil:
			successes++
			winner = decision.approved
		case errors.Is(decision.err, ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected concurrent decision error: %v", decision.err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent decisions: successes=%d conflicts=%d, want one each", successes, conflicts)
	}

	select {
	case askErr := <-result:
		if askErr != nil {
			t.Fatalf("Ask() error = %v", askErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the winning approval decision")
	}
	_ = winner // The winning decision is the only value released to the tool.
}

func TestResolveByIDWithPolicyRejectsPendingDecisionAfterOperationCancellation(t *testing.T) {
	broker := NewBroker()
	operationID := "operation-inactive"
	ctx := WithOperationScope(context.Background(), operationID, "0123456789abcdef01234567")
	events, unsubscribe, err := broker.Subscribe(operationID, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	result := make(chan error, 1)
	go func() {
		_, askErr := broker.Ask(ctx, agentic.ToolUse{Name: "run_command"})
		result <- askErr
	}()

	var request Event
	select {
	case request = <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pending approval")
	}
	if err := broker.ResolveByIDWithPolicy(context.Background(), request.Request.ID, operationID, true, false); !errors.Is(err, ErrOperationInactive) {
		t.Fatalf("inactive decision error = %v, want ErrOperationInactive", err)
	}
	if broker.PendingCount(operationID) != 1 {
		t.Fatal("inactive decision unexpectedly resolved the approval")
	}
	if err := broker.ResolveByIDWithPolicy(context.Background(), request.Request.ID, operationID, true, true); err != nil {
		t.Fatalf("active decision error = %v", err)
	}
	if err := broker.ResolveByIDWithPolicy(context.Background(), request.Request.ID, operationID, true, false); err != nil {
		t.Fatalf("same-decision retry after resolution = %v, want idempotent success", err)
	}
	if err := broker.ResolveByIDWithPolicy(context.Background(), request.Request.ID, operationID, false, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("opposite decision retry = %v, want ErrConflict", err)
	}
	if err := <-result; err != nil {
		t.Fatalf("Ask() error = %v", err)
	}
}

func TestResolvePreservesLegacyIDLessTUIRequests(t *testing.T) {
	broker := NewBroker()
	reply := make(chan bool, 1)
	request := Request{
		Call:  agentic.ToolUse{Name: "run_command"},
		Reply: reply,
	}
	if err := broker.Resolve(request, true); err != nil {
		t.Fatalf("Resolve() legacy request error = %v", err)
	}
	if err := broker.Resolve(request, false); err == nil {
		t.Fatal("second legacy resolution succeeded while the first reply was pending")
	}
	select {
	case approved := <-reply:
		if !approved {
			t.Fatal("legacy approval reply = false, want true")
		}
	case <-time.After(time.Second):
		t.Fatal("legacy approval reply was not delivered")
	}
}

func TestResolveRejectsLegacyRequestWithoutReplyChannel(t *testing.T) {
	broker := NewBroker()
	if err := broker.Resolve(Request{}, true); err == nil {
		t.Fatal("Resolve() without request ID or reply channel succeeded")
	}
}


func TestPendingTotalTracksApprovalsAcrossOperations(t *testing.T) {
	broker := NewBroker()
	requests := broker.Requests()
	type askResult struct {
		err error
	}
	results := make(chan askResult, 2)

	for _, operationID := range []string{"operation-one", "operation-two"} {
		ctx := WithOperationScope(context.Background(), operationID, "0123456789abcdef01234567")
		go func(ctx context.Context) {
			_, err := broker.Ask(ctx, agentic.ToolUse{Name: "run_command"})
			results <- askResult{err: err}
		}(ctx)
	}

	pending := make([]Request, 0, 2)
	for range 2 {
		select {
		case request := <-requests:
			pending = append(pending, request)
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pending approvals")
		}
	}
	if got := broker.PendingTotal(); got != 2 {
		t.Fatalf("PendingTotal() = %d, want 2", got)
	}

	if err := broker.ResolveByID(context.Background(), pending[0].ID, pending[0].OperationID, true); err != nil {
		t.Fatalf("resolve first approval: %v", err)
	}
	if got := broker.PendingTotal(); got != 1 {
		t.Fatalf("PendingTotal() after one decision = %d, want 1", got)
	}
	if err := broker.ResolveByID(context.Background(), pending[1].ID, pending[1].OperationID, false); err != nil {
		t.Fatalf("resolve second approval: %v", err)
	}
	if got := broker.PendingTotal(); got != 0 {
		t.Fatalf("PendingTotal() after all decisions = %d, want 0", got)
	}

	for range 2 {
		select {
		case result := <-results:
			if result.err != nil {
				t.Fatalf("Ask() error = %v", result.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for approval requests to settle")
		}
	}
}

func TestPendingTotalNilBroker(t *testing.T) {
	var broker *Broker
	if got := broker.PendingTotal(); got != 0 {
		t.Fatalf("nil broker PendingTotal() = %d, want 0", got)
	}
}
