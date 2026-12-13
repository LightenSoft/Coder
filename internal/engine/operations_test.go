package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testSessionID = "0123456789abcdef01234567"

type memoryOperationJournal struct {
	mu      sync.Mutex
	records []json.RawMessage
}

func (j *memoryOperationJournal) LoadOperationRecords() ([]json.RawMessage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	records := make([]json.RawMessage, len(j.records))
	for i := range j.records {
		records[i] = append(json.RawMessage(nil), j.records[i]...)
	}
	return records, nil
}

func (j *memoryOperationJournal) AppendOperationRecord(_ string, record json.RawMessage) error {
	if !json.Valid(record) {
		return errors.New("invalid JSON")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.records = append(j.records, append(json.RawMessage(nil), record...))
	return nil
}

type testOperationReconciler struct {
	result OperationReconciliation
	calls  atomic.Int32
}

func (r *testOperationReconciler) ReconcileOperation(_ context.Context, _ Operation) (OperationReconciliation, error) {
	r.calls.Add(1)
	return r.result, nil
}

func testManager(t *testing.T, journal OperationJournal, executor OperationExecutor, options OperationManagerOptions) *OperationManager {
	t.Helper()
	manager, err := NewOperationManager(context.Background(), journal, executor, options)
	if err != nil {
		t.Fatalf("NewOperationManager() error = %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := manager.Close(ctx); err != nil {
			t.Errorf("OperationManager.Close() error = %v", err)
		}
	})
	return manager
}

func waitForOperationState(t *testing.T, manager *OperationManager, id string, want OperationState) Operation {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		operation, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: id})
		if err == nil && operation.State == want {
			return operation
		}
		time.Sleep(time.Millisecond * 5)
	}
	operation, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: id})
	if err != nil {
		t.Fatalf("GetOperation() error = %v", err)
	}
	t.Fatalf("operation state = %q, want %q", operation.State, want)
	return Operation{}
}

func TestListOperationsFiltersSortsAndBoundsResults(t *testing.T) {
	journal := &memoryOperationJournal{}
	var clock atomic.Int64
	manager := testManager(t, journal, OperationExecutorFunc(func(context.Context, Operation, string, func(Event)) (OperationResult, error) {
		return OperationResult{FinalMessage: "done"}, nil
	}), OperationManagerOptions{
		Now: func() time.Time { return time.Unix(0, clock.Add(1)) },
	})

	sessionIDs := []string{
		testSessionID,
		"1123456789abcdef01234567",
		"2123456789abcdef01234567",
	}
	for index, sessionID := range sessionIDs {
		if _, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
			SessionID: sessionID, IdempotencyKey: fmt.Sprintf("list-%d", index), Prompt: "task",
		}); err != nil {
			t.Fatalf("SubmitOperation(%d) error = %v", index, err)
		}
	}

	listed, err := manager.ListOperations(context.Background(), ListOperationsRequest{Limit: 2})
	if err != nil {
		t.Fatalf("ListOperations() error = %v", err)
	}
	if len(listed.Operations) != 2 || !listed.Truncated {
		t.Fatalf("ListOperations() = %#v, want two newest results and truncated=true", listed)
	}
	if !listed.Operations[0].SubmittedAt.After(listed.Operations[1].SubmittedAt) {
		t.Fatalf("operations are not newest first: %#v", listed.Operations)
	}
	if listed.Operations[0].SessionID != sessionIDs[2] || listed.Operations[1].SessionID != sessionIDs[1] {
		t.Fatalf("newest operation order = %#v", listed.Operations)
	}

	filtered, err := manager.ListOperations(context.Background(), ListOperationsRequest{SessionID: sessionIDs[0]})
	if err != nil {
		t.Fatalf("ListOperations(session filter) error = %v", err)
	}
	if len(filtered.Operations) != 1 || filtered.Operations[0].SessionID != sessionIDs[0] || filtered.Truncated {
		t.Fatalf("filtered operations = %#v", filtered)
	}
	if _, err := manager.ListOperations(context.Background(), ListOperationsRequest{Limit: 201}); err == nil {
		t.Fatal("ListOperations() accepted a limit above the maximum")
	}
	if _, err := manager.ListOperations(context.Background(), ListOperationsRequest{Limit: -1}); err == nil {
		t.Fatal("ListOperations() accepted a negative limit")
	}
}

func TestSubmitOperationDeduplicatesConcurrentRetries(t *testing.T) {
	journal := &memoryOperationJournal{}
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	executor := OperationExecutorFunc(func(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
			return OperationResult{FinalMessage: "done"}, nil
		case <-ctx.Done():
			return OperationResult{}, ctx.Err()
		}
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{EventBufferSize: 8})

	const callers = 16
	results := make(chan Operation, callers)
	errorsSeen := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
				SessionID:      testSessionID,
				IdempotencyKey: "submit-001",
				Prompt:         "inspect the repository",
			})
			if err != nil {
				errorsSeen <- err
				return
			}
			results <- operation
		}()
	}
	wg.Wait()
	close(results)
	close(errorsSeen)
	for err := range errorsSeen {
		t.Errorf("SubmitOperation() error = %v", err)
	}
	var operationID string
	for result := range results {
		if operationID == "" {
			operationID = result.ID
		} else if result.ID != operationID {
			t.Fatalf("concurrent retries returned operation IDs %q and %q", operationID, result.ID)
		}
	}
	if operationID == "" {
		t.Fatal("no operation was accepted")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("accepted operation did not start")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("executor calls = %d, want exactly one", got)
	}
	close(release)
	waitForOperationState(t, manager, operationID, OperationStateSucceeded)
}

func TestSubmitOperationContextEndsAfterAcceptance(t *testing.T) {
	journal := &memoryOperationJournal{}
	started := make(chan struct{}, 1)
	finished := make(chan struct{})
	executor := OperationExecutorFunc(func(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		close(finished)
		return OperationResult{}, ctx.Err()
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})

	submitCtx, cancelSubmit := context.WithCancel(context.Background())
	operation, err := manager.SubmitOperation(submitCtx, SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "submit-context", Prompt: "keep running",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	cancelSubmit()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("operation did not start after submission context was cancelled")
	}
	select {
	case <-finished:
		t.Fatal("submission context cancellation cancelled accepted work")
	case <-time.After(30 * time.Millisecond):
	}
	if _, err := manager.CancelOperation(context.Background(), CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("explicit cancellation did not reach executor")
	}
	waitForOperationState(t, manager, operation.ID, OperationStateCancelled)
}

func TestSubmitOperationRejectsIdempotencyKeyReuseWithDifferentInput(t *testing.T) {
	journal := &memoryOperationJournal{}
	release := make(chan struct{})
	executor := OperationExecutorFunc(func(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		select {
		case <-release:
			return OperationResult{}, nil
		case <-ctx.Done():
			return OperationResult{}, ctx.Err()
		}
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})
	first, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "stable-key", Prompt: "first prompt",
	})
	if err != nil {
		t.Fatalf("first SubmitOperation() error = %v", err)
	}
	_, err = manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "stable-key", Prompt: "different prompt",
	})
	if !IsCode(err, CodeConflict) {
		t.Fatalf("second SubmitOperation() error = %v, want CodeConflict", err)
	}
	close(release)
	waitForOperationState(t, manager, first.ID, OperationStateSucceeded)
}

func TestCancelOperationIsIdempotentAndReportsTerminalOutcome(t *testing.T) {
	journal := &memoryOperationJournal{}
	started := make(chan struct{}, 1)
	executor := OperationExecutorFunc(func(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		started <- struct{}{}
		<-ctx.Done()
		return OperationResult{}, ctx.Err()
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "cancel-key", Prompt: "wait for cancellation",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	first, err := manager.CancelOperation(context.Background(), CancelOperationRequest{OperationID: operation.ID})
	if err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
	if first.State != OperationStateCancelling && first.State != OperationStateCancelled {
		t.Fatalf("first cancellation state = %q, want cancelling or cancelled", first.State)
	}
	terminal := waitForOperationState(t, manager, operation.ID, OperationStateCancelled)
	second, err := manager.CancelOperation(context.Background(), CancelOperationRequest{OperationID: operation.ID})
	if err != nil {
		t.Fatalf("repeated CancelOperation() error = %v", err)
	}
	if second.State != terminal.State {
		t.Fatalf("repeated cancellation state = %q, want terminal %q", second.State, terminal.State)
	}
}

func TestSubscribeOperationEventsReportsOverflowForSlowConsumer(t *testing.T) {
	journal := &memoryOperationJournal{}
	started := make(chan struct{}, 1)
	emitNow := make(chan struct{})
	emitted := make(chan struct{})
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, emit func(Event)) (OperationResult, error) {
		started <- struct{}{}
		<-emitNow
		emit(Event{Type: EventAssistantDelta, Text: &TextDelta{Channel: TextChannelAssistant, Text: "one"}})
		close(emitted)
		return OperationResult{FinalMessage: "done"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{EventBufferSize: 1})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "slow-consumer", Prompt: "emit",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stream, err := manager.SubscribeOperationEvents(context.Background(), SubscribeOperationEventsRequest{
		OperationID: operation.ID, AfterSequence: 1,
	})
	if err != nil {
		t.Fatalf("SubscribeOperationEvents() error = %v", err)
	}
	close(emitNow)
	select {
	case <-emitted:
	case <-time.After(time.Second):
		t.Fatal("executor did not publish its event")
	}
	event, ok := <-stream
	if !ok {
		t.Fatal("stream closed without an overflow marker")
	}
	if event.Type != EventStreamOverflow {
		t.Fatalf("event type = %q, want %q", event.Type, EventStreamOverflow)
	}
	if _, ok := <-stream; ok {
		t.Fatal("overflowed subscriber stream should close")
	}
	waitForOperationState(t, manager, operation.ID, OperationStateSucceeded)
}

func TestSubscribeOperationEventsPreservesOrderAndTerminalEvent(t *testing.T) {
	journal := &memoryOperationJournal{}
	started := make(chan struct{}, 1)
	emitNow := make(chan struct{})
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, emit func(Event)) (OperationResult, error) {
		started <- struct{}{}
		<-emitNow
		emit(Event{Type: EventAssistantDelta, Text: &TextDelta{Channel: TextChannelAssistant, Text: "a"}})
		emit(Event{Type: EventAssistantDelta, Text: &TextDelta{Channel: TextChannelAssistant, Text: "b"}})
		return OperationResult{FinalMessage: "ab"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{EventBufferSize: 8})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "ordered-stream", Prompt: "emit",
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stream, err := manager.SubscribeOperationEvents(context.Background(), SubscribeOperationEventsRequest{
		OperationID: operation.ID, AfterSequence: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	close(emitNow)

	var last uint64
	var sawTerminal bool
	for event := range stream {
		if event.Sequence <= last {
			t.Fatalf("event sequence %d did not increase after %d", event.Sequence, last)
		}
		if wantID := fmt.Sprintf("%s:%d", operation.ID, event.Sequence); event.EventID != wantID {
			t.Fatalf("event ID = %q, want stable operation-scoped ID %q", event.EventID, wantID)
		}
		last = event.Sequence
		if event.OperationID != operation.ID || event.SessionID != testSessionID {
			t.Fatalf("event correlation = %s/%s", event.OperationID, event.SessionID)
		}
		if event.Type == EventOperationCompleted {
			sawTerminal = true
		}
	}
	if !sawTerminal {
		t.Fatal("stream closed without a terminal completion event")
	}
}

func TestCloneOperationCopiesRecoveryFrontier(t *testing.T) {
	original := Operation{
		ID: "op-frontier",
		Reconciliation: &OperationReconciliation{
			State: RecoveryStateRecovered,
			Frontier: &RecoveryFrontier{
				JournalCursor: 12, SessionState: "idle", RunID: "run-12",
				CheckpointSelectionSupported: false,
			},
		},
	}
	clone := cloneOperation(original)
	clone.Reconciliation.Frontier.SessionState = "mutated"
	if original.Reconciliation.Frontier.SessionState != "idle" {
		t.Fatalf("operation clone shares recovery frontier: %#v", original.Reconciliation.Frontier)
	}
	eventSnapshot := operationEventSnapshot(original)
	eventClone := cloneOperationEventSnapshot(eventSnapshot)
	eventClone.Reconciliation.Frontier.RunID = "mutated"
	if eventSnapshot.Reconciliation.Frontier.RunID != "run-12" {
		t.Fatalf("event clone shares recovery frontier: %#v", eventSnapshot.Reconciliation.Frontier)
	}
}

func TestRestoreReadsVersionOneOperationJournal(t *testing.T) {
	request := SubmitOperationRequest{SessionID: testSessionID, IdempotencyKey: "legacy-journal", Prompt: "already completed"}
	record := operationJournalRecord{
		Version: 1, IdempotencyKeyHash: hashIdempotencyKey(request.IdempotencyKey),
		EventSequence: operationSequenceBlock, RequestFingerprint: requestFingerprint(request),
		Operation: Operation{
			ID: "op_legacy", SessionID: testSessionID, Kind: OperationKindPrompt,
			State: OperationStateInterrupted, SubmittedAt: time.Now().Add(-time.Minute),
			UpdatedAt: time.Now(), Reconciliation: &OperationReconciliation{State: RecoveryStateClean},
		},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	journal := &memoryOperationJournal{records: []json.RawMessage{raw}}
	manager := testManager(t, journal, OperationExecutorFunc(func(context.Context, Operation, string, func(Event)) (OperationResult, error) {
		return OperationResult{}, errors.New("legacy terminal operation must not execute")
	}), OperationManagerOptions{})
	loaded, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: "op_legacy"})
	if err != nil {
		t.Fatalf("load version-1 journal: %v", err)
	}
	if loaded.Reconciliation == nil || loaded.Reconciliation.Frontier != nil {
		t.Fatalf("legacy operation should load without a recovery frontier: %#v", loaded.Reconciliation)
	}
}

func TestRestoreMarksUncertainOperationAndDoesNotReplay(t *testing.T) {
	request := SubmitOperationRequest{SessionID: testSessionID, IdempotencyKey: "crashed-submit", Prompt: "maybe applied"}
	record := operationJournalRecord{
		Version:            operationJournalVersion,
		IdempotencyKeyHash: hashIdempotencyKey(request.IdempotencyKey),
		EventSequence:      operationSequenceBlock,
		RequestFingerprint: requestFingerprint(request),
		Operation: Operation{
			ID: "op_crashed", SessionID: testSessionID, Kind: OperationKindPrompt,
			State: OperationStateRunning, SubmittedAt: time.Now().Add(-time.Minute),
			StartedAt: time.Now().Add(-time.Minute), UpdatedAt: time.Now().Add(-time.Second),
		},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	journal := &memoryOperationJournal{records: []json.RawMessage{raw}}
	var executionCalls atomic.Int32
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		executionCalls.Add(1)
		return OperationResult{FinalMessage: "new work"}, nil
	})
	reconciler := &testOperationReconciler{result: OperationReconciliation{
		State: RecoveryStateRecovered, Warnings: []string{"tool effects were inspected"},
	}}
	manager := testManager(t, journal, executor, OperationManagerOptions{Reconciler: reconciler})

	recovered, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: "op_crashed"})
	if err != nil {
		t.Fatal(err)
	}
	if recovered.State != OperationStateNeedsReconciliation {
		t.Fatalf("restored state = %q, want needs_reconciliation", recovered.State)
	}
	retry, err := manager.SubmitOperation(context.Background(), request)
	if err != nil {
		t.Fatalf("retry SubmitOperation() error = %v", err)
	}
	if retry.ID != recovered.ID || retry.State != OperationStateNeedsReconciliation {
		t.Fatalf("retry returned %#v, want the recovered operation", retry)
	}
	if got := executionCalls.Load(); got != 0 {
		t.Fatalf("restored uncertain operation was replayed %d times", got)
	}

	reconciled, err := manager.ReconcileOperation(context.Background(), ReconcileOperationRequest{OperationID: recovered.ID})
	if err != nil {
		t.Fatalf("ReconcileOperation() error = %v", err)
	}
	if reconciled.State != OperationStateInterrupted || reconciled.Reconciliation == nil ||
		reconciled.Reconciliation.State != RecoveryStateRecovered {
		t.Fatalf("reconciliation result = %#v", reconciled)
	}

	next, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "after-reconcile", Prompt: "continue safely",
	})
	if err != nil {
		t.Fatalf("submit after safe reconciliation: %v", err)
	}
	waitForOperationState(t, manager, next.ID, OperationStateSucceeded)
	if got := executionCalls.Load(); got != 1 {
		t.Fatalf("executor calls = %d, want one new operation after reconciliation", got)
	}
}

func TestRestoreContinuesEventSequenceAfterReservedRange(t *testing.T) {
	request := SubmitOperationRequest{SessionID: testSessionID, IdempotencyKey: "sequence-key", Prompt: "sequence"}
	record := operationJournalRecord{
		Version: operationJournalVersion, IdempotencyKeyHash: hashIdempotencyKey(request.IdempotencyKey),
		EventSequence: operationSequenceBlock, RequestFingerprint: requestFingerprint(request),
		Operation: Operation{
			ID: "op_sequence", SessionID: testSessionID, Kind: OperationKindPrompt,
			State: OperationStateNeedsReconciliation, SubmittedAt: time.Now(), UpdatedAt: time.Now(),
		},
	}
	raw, _ := json.Marshal(record)
	journal := &memoryOperationJournal{records: []json.RawMessage{raw}}
	reconciler := &testOperationReconciler{result: OperationReconciliation{State: RecoveryStateClean}}
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, emit func(Event)) (OperationResult, error) {
		emit(Event{Type: EventAssistantDelta, Text: &TextDelta{Channel: TextChannelAssistant, Text: "continued"}})
		return OperationResult{FinalMessage: "continued"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{Reconciler: reconciler})
	if _, err := manager.ReconcileOperation(context.Background(), ReconcileOperationRequest{OperationID: "op_sequence"}); err != nil {
		t.Fatal(err)
	}
	reconciled, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: "op_sequence"})
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.EventCursor <= operationSequenceBlock {
		t.Fatalf("reconciliation event cursor = %d, want greater than reserved range %d", reconciled.EventCursor, operationSequenceBlock)
	}
	if _, err := manager.SubscribeOperationEvents(context.Background(), SubscribeOperationEventsRequest{
		OperationID: "op_sequence", AfterSequence: 0,
	}); !IsCode(err, CodeCursorExpired) {
		t.Fatalf("subscribe from expired pre-restart cursor error = %v, want CodeCursorExpired", err)
	}
	stream, err := manager.SubscribeOperationEvents(context.Background(), SubscribeOperationEventsRequest{
		OperationID: "op_sequence", AfterSequence: reconciled.EventCursor,
	})
	if err != nil {
		t.Fatalf("subscribe from recovered cursor: %v", err)
	}
	if _, ok := <-stream; ok {
		t.Fatal("interrupted operation should close its event stream after reconciliation")
	}
	next, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "sequence-next", Prompt: "new",
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForOperationState(t, manager, next.ID, OperationStateSucceeded)
}

func FuzzOperationIdentifierValidation(f *testing.F) {
	for _, seed := range []string{"", "0123456789abcdef01234567", "bad/id", "\x00", "op_0123456789abcdef"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		_ = validateSessionID(value)
		_ = validateOperationID(value)
		_ = validateIdempotencyKey(value)
	})
}

func TestOperationJournalRecordRejectsUnknownFields(t *testing.T) {
	_, err := decodeOperationJournalRecord(json.RawMessage(`{"version":1,"future":true}`))
	if err == nil {
		t.Fatal("unknown journal fields must be rejected")
	}
}

func TestOperationManagerRejectsInvalidDependenciesAndTimeout(t *testing.T) {
	if _, err := NewOperationManager(context.Background(), nil, OperationExecutorFunc(func(context.Context, Operation, string, func(Event)) (OperationResult, error) {
		return OperationResult{}, nil
	}), OperationManagerOptions{}); err == nil {
		t.Fatal("nil journal must be rejected")
	}
	if _, err := NewOperationManager(context.Background(), &memoryOperationJournal{}, nil, OperationManagerOptions{}); err == nil {
		t.Fatal("nil executor must be rejected")
	}
	if _, err := NewOperationManager(context.Background(), &memoryOperationJournal{}, OperationExecutorFunc(func(context.Context, Operation, string, func(Event)) (OperationResult, error) {
		return OperationResult{}, nil
	}), OperationManagerOptions{OperationTimeout: -time.Second}); err == nil {
		t.Fatal("negative operation timeout must be rejected")
	}
}

func TestOperationErrorsUseStableServiceCodes(t *testing.T) {
	journal := &memoryOperationJournal{}
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		return OperationResult{}, fmt.Errorf("underlying model failure")
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})
	operation, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "failure-key", Prompt: "fail",
	})
	if err != nil {
		t.Fatal(err)
	}
	failed := waitForOperationState(t, manager, operation.ID, OperationStateFailed)
	if failed.Failure == nil || failed.Failure.Code != CodeInternal {
		t.Fatalf("failure = %#v, want CodeInternal", failed.Failure)
	}
}

func TestRestoreMarksAwaitingApprovalForReconciliationWithoutRestartingPrompt(t *testing.T) {
	request := SubmitOperationRequest{SessionID: testSessionID, IdempotencyKey: "approval-crashed", Prompt: "waiting for approval"}
	record := operationJournalRecord{
		Version:            operationJournalVersion,
		IdempotencyKeyHash: hashIdempotencyKey(request.IdempotencyKey),
		EventSequence:      operationSequenceBlock,
		RequestFingerprint: requestFingerprint(request),
		Operation: Operation{
			ID: "op_approval_crashed", SessionID: testSessionID, Kind: OperationKindPrompt,
			State: OperationStateAwaitingApproval, SubmittedAt: time.Now().Add(-time.Minute),
			StartedAt: time.Now().Add(-time.Minute), UpdatedAt: time.Now().Add(-time.Second),
		},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	journal := &memoryOperationJournal{records: []json.RawMessage{raw}}
	var executionCalls atomic.Int32
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		executionCalls.Add(1)
		return OperationResult{FinalMessage: "must not restart"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})

	recovered, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: "op_approval_crashed"})
	if err != nil {
		t.Fatal(err)
	}
	if recovered.State != OperationStateNeedsReconciliation {
		t.Fatalf("restored approval operation state = %q, want needs_reconciliation", recovered.State)
	}
	if got := executionCalls.Load(); got != 0 {
		t.Fatalf("approval-waiting prompt restarted %d times after process recovery", got)
	}
}

func TestResolveInterruptedOperationFromCheckpointReleasesSessionWithoutReplay(t *testing.T) {
	request := SubmitOperationRequest{
		SessionID:      testSessionID,
		IdempotencyKey: "checkpoint-restore-crashed",
		Prompt:         "operation with unknown external effects",
	}
	record := operationJournalRecord{
		Version:            operationJournalVersion,
		IdempotencyKeyHash: hashIdempotencyKey(request.IdempotencyKey),
		EventSequence:      operationSequenceBlock,
		RequestFingerprint: requestFingerprint(request),
		Operation: Operation{
			ID:          "op_checkpoint_crashed",
			SessionID:   testSessionID,
			Kind:        OperationKindPrompt,
			State:       OperationStateNeedsReconciliation,
			SubmittedAt: time.Now().Add(-time.Minute),
			UpdatedAt:   time.Now().Add(-time.Second),
		},
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	journal := &memoryOperationJournal{records: []json.RawMessage{raw}}
	var calls atomic.Int32
	executor := OperationExecutorFunc(func(_ context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		calls.Add(1)
		return OperationResult{FinalMessage: "new explicit work"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})

	before, err := manager.GetOperation(context.Background(), GetOperationRequest{OperationID: "op_checkpoint_crashed"})
	if err != nil {
		t.Fatal(err)
	}
	if before.State != OperationStateNeedsReconciliation {
		t.Fatalf("initial state = %q, want needs_reconciliation", before.State)
	}

	resolved, err := manager.ResolveInterruptedOperationFromCheckpoint(context.Background(), before.ID)
	if err != nil {
		t.Fatalf("ResolveInterruptedOperationFromCheckpoint() error = %v", err)
	}
	if resolved.State != OperationStateInterrupted || resolved.Reconciliation == nil ||
		resolved.Reconciliation.State != RecoveryStateRecovered {
		t.Fatalf("checkpoint-resolved operation = %#v", resolved)
	}
	if !containsString(resolved.Reconciliation.Warnings, "A saved conversation checkpoint was selected. The interrupted operation's workspace and external side effects were not rolled back; inspect them before continuing.") {
		t.Fatalf("checkpoint restore warning missing: %#v", resolved.Reconciliation.Warnings)
	}
	active, err := manager.HasActiveOperation(context.Background(), testSessionID)
	if err != nil {
		t.Fatal(err)
	}
	if active {
		t.Fatal("checkpoint resolution did not release the blocked session")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("checkpoint resolution replayed the interrupted operation %d times", got)
	}

	next, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID:      testSessionID,
		IdempotencyKey: "after-checkpoint-fork",
		Prompt:         "continue from the selected conversation checkpoint",
	})
	if err != nil {
		t.Fatalf("submit after checkpoint fork: %v", err)
	}
	waitForOperationState(t, manager, next.ID, OperationStateSucceeded)
	if got := calls.Load(); got != 1 {
		t.Fatalf("executor calls = %d, want only the newly submitted operation", got)
	}
}

func TestResolveInterruptedOperationFromCheckpointRejectsActiveOperation(t *testing.T) {
	journal := &memoryOperationJournal{}
	executor := OperationExecutorFunc(func(ctx context.Context, _ Operation, _ string, _ func(Event)) (OperationResult, error) {
		<-ctx.Done()
		return OperationResult{}, ctx.Err()
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})
	active, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID:      testSessionID,
		IdempotencyKey: "still-running",
		Prompt:         "an active operation",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.ResolveInterruptedOperationFromCheckpoint(context.Background(), active.ID); err == nil {
		t.Fatal("expected active operation to reject checkpoint resolution")
	}
	if _, err := manager.CancelOperation(context.Background(), CancelOperationRequest{OperationID: active.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestSubmitOperationRetriesOnlyRetryableFailedOperation(t *testing.T) {
	journal := &memoryOperationJournal{}
	var calls atomic.Int32
	executor := OperationExecutorFunc(func(_ context.Context, operation Operation, _ string, _ func(Event)) (OperationResult, error) {
		if calls.Add(1) == 1 {
			return OperationResult{}, NewServiceError(CodeUnavailable, "temporary provider failure", true, nil)
		}
		if operation.RetryOfOperationID == "" {
			t.Error("retry execution did not receive its source operation ID")
		}
		return OperationResult{FinalMessage: "recovered"}, nil
	})
	manager := testManager(t, journal, executor, OperationManagerOptions{})

	first, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "first-attempt", Prompt: "Inspect the API contract",
	})
	if err != nil {
		t.Fatalf("first SubmitOperation() error = %v", err)
	}
	failed := waitForOperationState(t, manager, first.ID, OperationStateFailed)
	if failed.Failure == nil || !failed.Failure.Retryable {
		t.Fatalf("first failure = %#v, want retryable", failed.Failure)
	}

	retried, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID:          testSessionID,
		IdempotencyKey:     "second-attempt",
		Prompt:             "Inspect the API contract",
		RetryOfOperationID: first.ID,
	})
	if err != nil {
		t.Fatalf("retry SubmitOperation() error = %v", err)
	}
	if retried.ID == first.ID || retried.RetryOfOperationID != first.ID {
		t.Fatalf("retry operation = %#v, want a new operation linked to %q", retried, first.ID)
	}
	succeeded := waitForOperationState(t, manager, retried.ID, OperationStateSucceeded)
	if succeeded.Result == nil || succeeded.Result.FinalMessage != "recovered" {
		t.Fatalf("retry result = %#v", succeeded.Result)
	}

	restoredManager, err := NewOperationManager(context.Background(), journal, executor, OperationManagerOptions{})
	if err != nil {
		t.Fatalf("restore operation manager: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := restoredManager.Close(ctx); err != nil {
			t.Errorf("close restored operation manager: %v", err)
		}
	}()
	restored, err := restoredManager.GetOperation(context.Background(), GetOperationRequest{OperationID: retried.ID})
	if err != nil {
		t.Fatalf("GetOperation() after journal restore: %v", err)
	}
	if restored.RetryOfOperationID != first.ID {
		t.Fatalf("restored retry source = %q, want %q", restored.RetryOfOperationID, first.ID)
	}
}

func TestSubmitOperationRejectsRetryOfNonRetryableFailure(t *testing.T) {
	executor := OperationExecutorFunc(func(context.Context, Operation, string, func(Event)) (OperationResult, error) {
		return OperationResult{}, NewServiceError(CodeFailedPrecondition, "unsafe to retry", false, nil)
	})
	manager := testManager(t, &memoryOperationJournal{}, executor, OperationManagerOptions{})
	first, err := manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID: testSessionID, IdempotencyKey: "non-retryable", Prompt: "Change infrastructure",
	})
	if err != nil {
		t.Fatalf("first SubmitOperation() error = %v", err)
	}
	waitForOperationState(t, manager, first.ID, OperationStateFailed)

	_, err = manager.SubmitOperation(context.Background(), SubmitOperationRequest{
		SessionID:          testSessionID,
		IdempotencyKey:     "unsafe-retry",
		Prompt:             "Change infrastructure",
		RetryOfOperationID: first.ID,
	})
	if !IsCode(err, CodeFailedPrecondition) {
		t.Fatalf("retry error = %v, want failed_precondition", err)
	}
}

func TestRequestFingerprintPreservesLegacySubmissionsAndScopesRetries(t *testing.T) {
	normal := SubmitOperationRequest{
		SessionID: testSessionID,
		Prompt:    "continue after restart",
	}
	legacy := sha256.Sum256([]byte(normal.SessionID + "\x00" + normal.Prompt))
	if got, want := requestFingerprint(normal), hex.EncodeToString(legacy[:]); got != want {
		t.Fatalf("normal request fingerprint = %q, want legacy fingerprint %q", got, want)
	}

	retry := normal
	retry.RetryOfOperationID = "op_original"
	if requestFingerprint(retry) == requestFingerprint(normal) {
		t.Fatal("retry fingerprint must be distinct from a normal prompt submission")
	}
	otherRetry := retry
	otherRetry.RetryOfOperationID = "op_other"
	if requestFingerprint(otherRetry) == requestFingerprint(retry) {
		t.Fatal("retry fingerprint must include its source operation ID")
	}
}
