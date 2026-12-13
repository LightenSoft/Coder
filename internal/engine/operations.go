package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	operationJournalVersion = 2
	maxIdempotencyKeyBytes  = 256
	maxOperationPromptBytes = 1 << 20
	defaultEventBufferSize  = 256
	operationSequenceBlock  = 256
)

// OperationJournal persists operation snapshots in the same workspace scope
// as their owning sessions. Records are append-only; LoadOperationRecords must
// return them in per-operation append order.
type OperationJournal interface {
	LoadOperationRecords() ([]json.RawMessage, error)
	AppendOperationRecord(sessionID string, record json.RawMessage) error
}

// OperationExecutor runs one accepted prompt. It receives a service-owned
// context, not the SubmitOperation caller's context. emit must be non-blocking;
// OperationManager assigns event sequence numbers and enforces subscriber
// backpressure.
type OperationExecutor interface {
	ExecuteOperation(ctx context.Context, operation Operation, prompt string, emit func(Event)) (OperationResult, error)
}

// OperationExecutorFunc adapts a function to OperationExecutor.
type OperationExecutorFunc func(context.Context, Operation, string, func(Event)) (OperationResult, error)

func (f OperationExecutorFunc) ExecuteOperation(ctx context.Context, operation Operation, prompt string, emit func(Event)) (OperationResult, error) {
	return f(ctx, operation, prompt, emit)
}

// OperationReconciler inspects the durable execution journal after an
// interruption. It must not replay a tool whose side effects are uncertain.
type OperationReconciler interface {
	ReconcileOperation(ctx context.Context, operation Operation) (OperationReconciliation, error)
}

// OperationManagerOptions configures bounded event retention and execution
// deadlines. A zero OperationTimeout means accepted operations have no
// manager-imposed deadline; callers may still cancel them explicitly.
type OperationManagerOptions struct {
	EventBufferSize  int
	OperationTimeout time.Duration
	Reconciler       OperationReconciler
	NewOperationID   func() (string, error)
	Now              func() time.Time
}

type operationJournalRecord struct {
	Version            int       `json:"version"`
	IdempotencyKeyHash string    `json:"idempotency_key_hash"`
	EventSequence      uint64    `json:"event_sequence"`
	RequestFingerprint string    `json:"request_fingerprint"`
	Operation          Operation `json:"operation"`
}

type operationEntry struct {
	operation       Operation
	idempotencyHash string
	fingerprint     string
	prompt          string
	cancel          context.CancelFunc
	sequence        uint64
	sequenceLimit   uint64
	events          []Event
	replayFloor     uint64
	subscribers     map[uint64]*operationSubscriber
	reconcileMu     sync.Mutex
}

type operationSubscriber struct {
	events chan Event
	done   chan struct{}
	closed bool
}

// OperationManager owns accepted operation lifetimes independently of
// individual transport connections. It serializes acceptance, idempotency,
// state transitions, event ordering and bounded subscriber delivery.
type OperationManager struct {
	journal    OperationJournal
	executor   OperationExecutor
	reconciler OperationReconciler
	ctx        context.Context
	cancel     context.CancelFunc
	timeout    time.Duration
	eventSize  int
	newID      func() (string, error)
	now        func() time.Time

	mu              sync.Mutex
	closed          bool
	operations      map[string]*operationEntry
	idempotency     map[string]string
	activeBySession map[string]string
	nextSubscriber  uint64
	wg              sync.WaitGroup
}

// NewOperationManager restores the workspace operation journal before
// accepting work. Any operation that was non-terminal at the previous process
// boundary is changed to needs_reconciliation and is never automatically run.
func NewOperationManager(ctx context.Context, journal OperationJournal, executor OperationExecutor, opts OperationManagerOptions) (*OperationManager, error) {
	if journal == nil {
		return nil, errors.New("operation manager requires a journal")
	}
	if executor == nil {
		return nil, errors.New("operation manager requires an executor")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.EventBufferSize <= 0 {
		opts.EventBufferSize = defaultEventBufferSize
	}
	if opts.OperationTimeout < 0 {
		return nil, fmt.Errorf("operation timeout must not be negative")
	}
	if opts.EventBufferSize > 4096 {
		return nil, fmt.Errorf("event buffer size must not exceed 4096")
	}
	if opts.NewOperationID == nil {
		opts.NewOperationID = newOperationID
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}

	managerCtx, cancel := context.WithCancel(ctx)
	manager := &OperationManager{
		journal:         journal,
		executor:        executor,
		reconciler:      opts.Reconciler,
		ctx:             managerCtx,
		cancel:          cancel,
		timeout:         opts.OperationTimeout,
		eventSize:       opts.EventBufferSize,
		newID:           opts.NewOperationID,
		now:             opts.Now,
		operations:      make(map[string]*operationEntry),
		idempotency:     make(map[string]string),
		activeBySession: make(map[string]string),
	}
	if err := manager.restore(); err != nil {
		cancel()
		return nil, fmt.Errorf("restore operation journal: %w", err)
	}
	return manager, nil
}

func (m *OperationManager) restore() error {
	records, err := m.journal.LoadOperationRecords()
	if err != nil {
		return err
	}

	latest := make(map[string]operationJournalRecord)
	for index, raw := range records {
		record, err := decodeOperationJournalRecord(raw)
		if err != nil {
			return fmt.Errorf("decode operation journal record %d: %w", index, err)
		}
		if record.Version < 1 || record.Version > operationJournalVersion {
			return fmt.Errorf("unsupported operation journal version %d", record.Version)
		}
		if err := validateJournalRecord(record); err != nil {
			return fmt.Errorf("invalid operation journal record %d: %w", index, err)
		}
		if previous, ok := latest[record.Operation.ID]; ok {
			if previous.IdempotencyKeyHash != record.IdempotencyKeyHash ||
				previous.RequestFingerprint != record.RequestFingerprint ||
				previous.Operation.SessionID != record.Operation.SessionID ||
				previous.EventSequence > record.EventSequence {
				return fmt.Errorf("operation %q changed identity or moved its event sequence backwards", record.Operation.ID)
			}
		}
		latest[record.Operation.ID] = record
	}

	for _, record := range latest {
		op := cloneOperation(record.Operation)
		entry := &operationEntry{
			operation:       op,
			idempotencyHash: record.IdempotencyKeyHash,
			sequence:        record.EventSequence,
			sequenceLimit:   record.EventSequence,
			fingerprint:     record.RequestFingerprint,
			replayFloor:     record.EventSequence,
			subscribers:     make(map[uint64]*operationSubscriber),
		}
		entry.operation.EventCursor = entry.sequence
		if !op.State.IsTerminal() && !hasSuccessfulReconciliation(op) && op.State != OperationStateNeedsReconciliation {
			entry.operation.State = OperationStateNeedsReconciliation
			entry.operation.EventCursor = entry.sequence
			entry.operation.UpdatedAt = m.clock()
			if err := m.persistLocked(entry); err != nil {
				return fmt.Errorf("mark interrupted operation %q for reconciliation: %w", op.ID, err)
			}
		}

		if previousID, exists := m.idempotency[entry.idempotencyHash]; exists && previousID != op.ID {
			previous := m.operations[previousID]
			if previous == nil || previous.fingerprint != entry.fingerprint {
				return fmt.Errorf("idempotency key %q is associated with conflicting submissions", entry.idempotencyHash)
			}
			return fmt.Errorf("idempotency key %q is associated with multiple operations", entry.idempotencyHash)
		}
		m.operations[op.ID] = entry
		m.idempotency[entry.idempotencyHash] = op.ID
		if blocksSession(entry.operation) {
			if activeID := m.activeBySession[op.SessionID]; activeID != "" && activeID != op.ID {
				return fmt.Errorf("session %q has multiple unresolved operations", op.SessionID)
			}
			m.activeBySession[op.SessionID] = op.ID
		}
	}
	return nil
}

func decodeOperationJournalRecord(raw json.RawMessage) (operationJournalRecord, error) {
	if !json.Valid(raw) {
		return operationJournalRecord{}, errors.New("record is not valid JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record operationJournalRecord
	if err := decoder.Decode(&record); err != nil {
		return operationJournalRecord{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return operationJournalRecord{}, errors.New("record contains trailing JSON data")
	}
	return record, nil
}

func validateJournalRecord(record operationJournalRecord) error {
	if record.Version <= 0 {
		return errors.New("journal version must be positive")
	}
	if err := validateOperationID(record.Operation.ID); err != nil {
		return err
	}
	if err := validateSessionID(record.Operation.SessionID); err != nil {
		return err
	}
	if err := validateIdempotencyKeyHash(record.IdempotencyKeyHash); err != nil {
		return err
	}
	if len(record.RequestFingerprint) != sha256.Size*2 {
		return errors.New("request fingerprint has an invalid length")
	}
	if _, err := hex.DecodeString(record.RequestFingerprint); err != nil {
		return errors.New("request fingerprint is not hexadecimal")
	}
	if record.Operation.Kind != OperationKindPrompt || !validOperationState(record.Operation.State) {
		return errors.New("operation kind or state is invalid")
	}
	if record.Operation.RetryOfOperationID != "" {
		if err := validateOperationID(record.Operation.RetryOfOperationID); err != nil {
			return fmt.Errorf("retry source operation ID: %w", err)
		}
	}
	return nil
}

// SubmitOperation persists acceptance before starting the executor. The
// caller's context is used only during acceptance; after the durable record is
// written, operation lifetime belongs to the manager.
func (m *OperationManager) SubmitOperation(ctx context.Context, request SubmitOperationRequest) (Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}
	if err := validateSessionID(request.SessionID); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}
	if strings.TrimSpace(request.Prompt) == "" || !utf8.ValidString(request.Prompt) || len(request.Prompt) > maxOperationPromptBytes {
		return Operation{}, invalidArgument("prompt must be non-empty valid UTF-8 and no larger than 1 MiB")
	}
	if request.RetryOfOperationID != "" {
		if err := validateOperationID(request.RetryOfOperationID); err != nil {
			return Operation{}, invalidArgument(err.Error())
		}
	}

	fingerprint := requestFingerprint(request)
	m.mu.Lock()
	if m.closed || m.ctx.Err() != nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeUnavailable, "operation manager is stopping", true, nil)
	}
	idempotencyHash := hashIdempotencyKey(request.IdempotencyKey)
	if existingID := m.idempotency[idempotencyHash]; existingID != "" {
		existing := m.operations[existingID]
		if existing == nil {
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeInternal, "idempotency index is inconsistent", false, nil)
		}
		if existing.fingerprint != fingerprint {
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeConflict, "idempotency key was already used for a different submission", false, nil)
		}
		snapshot := cloneOperation(existing.operation)
		snapshot.EventCursor = existing.sequence
		m.mu.Unlock()
		return snapshot, nil
	}
	if request.RetryOfOperationID != "" {
		previous := m.operations[request.RetryOfOperationID]
		if previous == nil || previous.operation.SessionID != request.SessionID {
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeNotFound, "retry source operation was not found for this session", false, nil)
		}
		if previous.operation.State != OperationStateFailed ||
			previous.operation.Failure == nil ||
			!previous.operation.Failure.Retryable {
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeFailedPrecondition, "only the latest failed operation marked retryable can be retried", false, nil)
		}
	}

	if activeID := m.activeBySession[request.SessionID]; activeID != "" {
		active := m.operations[activeID]
		if active != nil && blocksSession(active.operation) {
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeConflict, "session already has an unresolved operation", false, nil)
		}
		delete(m.activeBySession, request.SessionID)
	}

	id, err := m.newID()
	if err != nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeInternal, "generate operation ID", false, err)
	}
	if err := validateOperationID(id); err != nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeInternal, "operation ID generator returned an invalid ID", false, err)
	}
	if _, exists := m.operations[id]; exists {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeInternal, "operation ID generator returned a duplicate ID", false, nil)
	}

	now := m.clock()
	entry := &operationEntry{
		operation: Operation{
			ID:                 id,
			SessionID:          request.SessionID,
			Kind:               OperationKindPrompt,
			State:              OperationStateQueued,
			SubmittedAt:        now,
			UpdatedAt:          now,
			RetryOfOperationID: request.RetryOfOperationID,
		},
		idempotencyHash: hashIdempotencyKey(request.IdempotencyKey),
		fingerprint:     fingerprint,
		prompt:          request.Prompt,
		sequenceLimit:   operationSequenceBlock,
		replayFloor:     0,
		subscribers:     make(map[uint64]*operationSubscriber),
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return Operation{}, contextServiceError(err)
	}
	if err := m.persistLocked(entry); err != nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeUnavailable, "could not durably accept operation", true, err)
	}

	var operationCtx context.Context
	var operationCancel context.CancelFunc
	if m.timeout > 0 {
		operationCtx, operationCancel = context.WithTimeout(m.ctx, m.timeout)
	} else {
		operationCtx, operationCancel = context.WithCancel(m.ctx)
	}
	entry.cancel = operationCancel
	m.operations[id] = entry
	m.idempotency[entry.idempotencyHash] = id
	m.activeBySession[entry.operation.SessionID] = id
	m.wg.Add(1)
	m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
	snapshot := cloneOperation(entry.operation)
	m.mu.Unlock()

	go func() {
		defer operationCancel()
		m.run(id, operationCtx)
	}()
	return snapshot, nil
}

// FindIdempotentOperation checks the durable idempotency index before the
// runtime applies session-resume policy. This lets a host safely retry a
// submission after losing its original response, including after process
// restart when the accepted operation still needs reconciliation.
func (m *OperationManager) FindIdempotentOperation(ctx context.Context, request SubmitOperationRequest) (Operation, bool, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, false, contextServiceError(err)
	}
	if err := validateSessionID(request.SessionID); err != nil {
		return Operation{}, false, invalidArgument(err.Error())
	}
	if err := validateIdempotencyKey(request.IdempotencyKey); err != nil {
		return Operation{}, false, invalidArgument(err.Error())
	}
	if strings.TrimSpace(request.Prompt) == "" || !utf8.ValidString(request.Prompt) || len(request.Prompt) > maxOperationPromptBytes {
		return Operation{}, false, invalidArgument("prompt must be non-empty valid UTF-8 and no larger than 1 MiB")
	}

	fingerprint := requestFingerprint(request)
	idempotencyHash := hashIdempotencyKey(request.IdempotencyKey)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Operation{}, false, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	existingID := m.idempotency[idempotencyHash]
	if existingID == "" {
		return Operation{}, false, nil
	}
	existing := m.operations[existingID]
	if existing == nil {
		return Operation{}, false, NewServiceError(CodeInternal, "idempotency index is inconsistent", false, nil)
	}
	if existing.fingerprint != fingerprint {
		return Operation{}, false, NewServiceError(CodeConflict, "idempotency key was already used for a different submission", false, nil)
	}
	snapshot := cloneOperation(existing.operation)
	snapshot.EventCursor = existing.sequence
	return snapshot, true, nil
}

// LatestOperationForSession returns the most recently submitted operation for a
// session, including terminal outcomes. The returned snapshot never includes the
// original prompt or mutable manager-owned data.
func (m *OperationManager) LatestOperationForSession(ctx context.Context, sessionID string) (*Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, contextServiceError(err)
	}
	if err := validateSessionID(sessionID); err != nil {
		return nil, invalidArgument(err.Error())
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}

	var latest *operationEntry
	for _, entry := range m.operations {
		if entry.operation.SessionID != sessionID {
			continue
		}
		if latest == nil ||
			entry.operation.SubmittedAt.After(latest.operation.SubmittedAt) ||
			(entry.operation.SubmittedAt.Equal(latest.operation.SubmittedAt) && entry.operation.ID > latest.operation.ID) {
			latest = entry
		}
	}
	if latest == nil {
		return nil, nil
	}
	snapshot := cloneOperation(latest.operation)
	snapshot.EventCursor = latest.sequence
	return &snapshot, nil
}

// HasActiveOperation reports whether a session currently owns work that blocks
// another prompt or session closure, including work awaiting reconciliation.
func (m *OperationManager) HasActiveOperation(ctx context.Context, sessionID string) (bool, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return false, contextServiceError(err)
	}
	if err := validateSessionID(sessionID); err != nil {
		return false, invalidArgument(err.Error())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	return m.activeBySession[sessionID] != "", nil
}

// ActiveOperationCount returns the number of sessions with unresolved work.
func (m *OperationManager) ActiveOperationCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.activeBySession)
}

// GetOperation returns an authoritative operation snapshot. It is safe to call
// repeatedly after reconnect; callers must not resubmit a prompt to infer state.

// ListOperations returns the newest bounded operation snapshots. The manager
// is workspace-scoped, so an empty SessionID lists tasks across its sessions.
func (m *OperationManager) ListOperations(ctx context.Context, request ListOperationsRequest) (ListOperationsResult, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return ListOperationsResult{}, contextServiceError(err)
	}
	if request.SessionID != "" {
		if err := validateSessionID(request.SessionID); err != nil {
			return ListOperationsResult{}, invalidArgument(err.Error())
		}
	}
	limit := request.Limit
	if limit == 0 {
		limit = 50
	}
	if limit < 1 || limit > 200 {
		return ListOperationsResult{}, invalidArgument("operation list limit must be between 1 and 200")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ListOperationsResult{}, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	operations := make([]Operation, 0, len(m.operations))
	for _, entry := range m.operations {
		if request.SessionID != "" && entry.operation.SessionID != request.SessionID {
			continue
		}
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		operations = append(operations, snapshot)
	}
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].SubmittedAt.Equal(operations[j].SubmittedAt) {
			return operations[i].ID > operations[j].ID
		}
		return operations[i].SubmittedAt.After(operations[j].SubmittedAt)
	})
	truncated := len(operations) > limit
	if truncated {
		operations = operations[:limit]
	}
	if operations == nil {
		operations = []Operation{}
	}
	return ListOperationsResult{Operations: operations, Truncated: truncated}, nil
}

func (m *OperationManager) GetOperation(ctx context.Context, request GetOperationRequest) (Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}
	if err := validateOperationID(request.OperationID); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Operation{}, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[request.OperationID]
	if entry == nil {
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	snapshot := cloneOperation(entry.operation)
	snapshot.EventCursor = entry.sequence
	return snapshot, nil
}

// CancelOperation is idempotent. It returns a cancelling snapshot while
// cooperative cancellation is pending, or the existing terminal snapshot
// when completion won the race.
func (m *OperationManager) CancelOperation(ctx context.Context, request CancelOperationRequest) (Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}
	if err := validateOperationID(request.OperationID); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[request.OperationID]
	if entry == nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if entry.operation.State.IsTerminal() {
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		m.mu.Unlock()
		return snapshot, nil
	}
	if entry.operation.State == OperationStateNeedsReconciliation || entry.operation.State == OperationStateInterrupted {
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		m.mu.Unlock()
		return snapshot, nil
	}
	if entry.operation.State != OperationStateCancelling {
		previous := cloneOperation(entry.operation)
		entry.operation.State = OperationStateCancelling
		entry.operation.UpdatedAt = m.clock()
		if err := m.persistLocked(entry); err != nil {
			entry.operation = previous
			m.mu.Unlock()
			return Operation{}, NewServiceError(CodeUnavailable, "could not persist cancellation request", true, err)
		}
		m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
	}
	cancel := entry.cancel
	snapshot := cloneOperation(entry.operation)
	snapshot.EventCursor = entry.sequence
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return snapshot, nil
}

// SubscribeOperationEvents replays retained events after AfterSequence, then
// streams new events. A slow subscriber is closed with EventStreamOverflow;
// it never blocks agent execution or causes an unbounded queue.
func (m *OperationManager) SubscribeOperationEvents(ctx context.Context, request SubscribeOperationEventsRequest) (<-chan Event, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, contextServiceError(err)
	}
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
	if request.AfterSequence < entry.replayFloor {
		m.mu.Unlock()
		return nil, NewServiceError(CodeCursorExpired, "event history is unavailable after engine restart; refresh the operation snapshot", false, nil)
	}
	if request.AfterSequence > entry.sequence {
		m.mu.Unlock()
		return nil, invalidArgument("event cursor is ahead of the operation")
	}
	if len(entry.events) > 0 {
		first := entry.events[0].Sequence
		if request.AfterSequence < first-1 {
			m.mu.Unlock()
			return nil, NewServiceError(CodeCursorExpired, "event cursor is outside the retained history window", false, nil)
		}
	}

	sub := &operationSubscriber{events: make(chan Event, m.eventSize), done: make(chan struct{})}
	for _, event := range entry.events {
		if event.Sequence > request.AfterSequence {
			sub.events <- cloneEvent(event)
		}
	}
	if entry.operation.State.IsTerminal() || hasSuccessfulReconciliation(entry.operation) {
		close(sub.done)
		close(sub.events)
		m.mu.Unlock()
		return sub.events, nil
	}
	m.nextSubscriber++
	subscriberID := m.nextSubscriber
	entry.subscribers[subscriberID] = sub
	m.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
		case <-m.ctx.Done():
		case <-sub.done:
		}
		m.removeSubscriber(request.OperationID, subscriberID)
	}()
	return sub.events, nil
}

// ResolveInterruptedOperationFromCheckpoint releases a needs-reconciliation
// operation only after the host explicitly selects a previously saved
// conversation checkpoint. It does not infer or undo external tool effects;
// the returned interruption warning and uncertain tool names are preserved.
func (m *OperationManager) ResolveInterruptedOperationFromCheckpoint(
	ctx context.Context,
	operationID string,
) (Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}
	if err := validateOperationID(operationID); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Operation{}, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[operationID]
	if entry == nil {
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if entry.operation.State.IsTerminal() ||
		(entry.operation.State == OperationStateInterrupted && hasSuccessfulReconciliation(entry.operation)) {
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		return snapshot, nil
	}
	if entry.operation.State != OperationStateNeedsReconciliation &&
		entry.operation.State != OperationStateInterrupted {
		return Operation{}, NewServiceError(CodeFailedPrecondition, "operation is still active and cannot be forked from a checkpoint", false, nil)
	}

	previous := cloneOperation(entry.operation)
	if entry.operation.Reconciliation == nil {
		entry.operation.Reconciliation = &OperationReconciliation{
			State: RecoveryStateRecovered,
		}
	}
	reconciliation := *entry.operation.Reconciliation
	reconciliation.UncertainToolNames = append([]string(nil), reconciliation.UncertainToolNames...)
	reconciliation.Warnings = append([]string(nil), reconciliation.Warnings...)
	reconciliation.State = RecoveryStateRecovered
	reconciliation.ReconciledAt = m.clock()
	const checkpointWarning = "A saved conversation checkpoint was selected. The interrupted operation's workspace and external side effects were not rolled back; inspect them before continuing."
	if !containsString(reconciliation.Warnings, checkpointWarning) {
		reconciliation.Warnings = append(reconciliation.Warnings, checkpointWarning)
	}
	entry.operation.Reconciliation = &reconciliation
	entry.operation.State = OperationStateInterrupted
	entry.operation.UpdatedAt = m.clock()
	if err := m.persistLocked(entry); err != nil {
		entry.operation = previous
		return Operation{}, NewServiceError(CodeUnavailable, "could not persist checkpoint-based interruption", true, err)
	}
	if m.activeBySession[entry.operation.SessionID] == entry.operation.ID {
		delete(m.activeBySession, entry.operation.SessionID)
	}
	m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
	m.publishLocked(entry, Event{Type: EventOperationInterrupted, Operation: operationEventSnapshot(entry.operation)})
	m.closeSubscribersLocked(entry)
	snapshot := cloneOperation(entry.operation)
	snapshot.EventCursor = entry.sequence
	return snapshot, nil
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ReconcileOperation delegates uncertain execution recovery to the runtime's
// durable Agentic-journal adapter. A missing reconciler fails closed.
func (m *OperationManager) ReconcileOperation(ctx context.Context, request ReconcileOperationRequest) (Operation, error) {
	ctx = nonNilContext(ctx)
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}
	if err := validateOperationID(request.OperationID); err != nil {
		return Operation{}, invalidArgument(err.Error())
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeUnavailable, "operation manager is closed", true, nil)
	}
	entry := m.operations[request.OperationID]
	if entry == nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if entry.operation.State.IsTerminal() || hasSuccessfulReconciliation(entry.operation) {
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		m.mu.Unlock()
		return snapshot, nil
	}
	if entry.operation.State != OperationStateNeedsReconciliation && entry.operation.State != OperationStateInterrupted {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeFailedPrecondition, "operation does not require reconciliation", false, nil)
	}
	reconcileMu := &entry.reconcileMu
	m.mu.Unlock()

	reconcileMu.Lock()
	defer reconcileMu.Unlock()

	m.mu.Lock()
	entry = m.operations[request.OperationID]
	if entry == nil {
		m.mu.Unlock()
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	if entry.operation.State.IsTerminal() || hasSuccessfulReconciliation(entry.operation) {
		snapshot := cloneOperation(entry.operation)
		snapshot.EventCursor = entry.sequence
		m.mu.Unlock()
		return snapshot, nil
	}
	operation := cloneOperation(entry.operation)
	m.mu.Unlock()

	if m.reconciler == nil {
		return Operation{}, NewServiceError(CodeFailedPrecondition, "operation reconciliation is not configured", false, nil)
	}
	reconciliation, err := m.reconciler.ReconcileOperation(ctx, operation)
	if err != nil {
		return Operation{}, WrapServiceError(err, "reconcile operation")
	}
	if reconciliation.State != RecoveryStateClean &&
		reconciliation.State != RecoveryStateRecovered &&
		reconciliation.State != RecoveryStateNeedsAttention {
		return Operation{}, NewServiceError(CodeInternal, "reconciler returned an invalid recovery state", false, nil)
	}
	if err := ctx.Err(); err != nil {
		return Operation{}, contextServiceError(err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	entry = m.operations[request.OperationID]
	if entry == nil {
		return Operation{}, NewServiceError(CodeNotFound, "operation was not found", false, nil)
	}
	previous := cloneOperation(entry.operation)
	if reconciliation.ReconciledAt.IsZero() {
		reconciliation.ReconciledAt = m.clock()
	}
	entry.operation.Reconciliation = cloneReconciliationPointer(&reconciliation)
	if reconciliation.State == RecoveryStateNeedsAttention {
		entry.operation.State = OperationStateNeedsReconciliation
	} else {
		entry.operation.State = OperationStateInterrupted
	}
	entry.operation.UpdatedAt = m.clock()
	if err := m.persistLocked(entry); err != nil {
		entry.operation = previous
		return Operation{}, NewServiceError(CodeUnavailable, "could not persist operation reconciliation", true, err)
	}
	if !blocksSession(entry.operation) && m.activeBySession[entry.operation.SessionID] == entry.operation.ID {
		delete(m.activeBySession, entry.operation.SessionID)
	}
	m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
	if hasSuccessfulReconciliation(entry.operation) {
		m.publishLocked(entry, Event{Type: EventOperationInterrupted, Operation: operationEventSnapshot(entry.operation)})
		m.closeSubscribersLocked(entry)
	}
	snapshot := cloneOperation(entry.operation)
	snapshot.EventCursor = entry.sequence
	return snapshot, nil
}

// Close stops accepting work, requests cancellation of running operations,
// closes subscribers and waits for accepted executors to settle up to ctx.
func (m *OperationManager) Close(ctx context.Context) error {
	ctx = nonNilContext(ctx)
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		for _, entry := range m.operations {
			if entry.cancel == nil || entry.operation.State.IsTerminal() {
				continue
			}
			if entry.operation.State != OperationStateCancelling {
				previous := cloneOperation(entry.operation)
				entry.operation.State = OperationStateCancelling
				entry.operation.UpdatedAt = m.clock()
				if err := m.persistLocked(entry); err != nil {
					entry.operation = previous
					entry.operation.State = OperationStateNeedsReconciliation
					entry.operation.UpdatedAt = m.clock()
					entry.operation.Failure = NewServiceError(CodeUnavailable, "operation state could not be persisted during shutdown", true, err)
					_ = m.persistLocked(entry)
				}
				m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
			}
		}
		m.cancel()
		for _, entry := range m.operations {
			m.closeSubscribersLocked(entry)
		}
	}
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *OperationManager) run(operationID string, ctx context.Context) {
	defer m.wg.Done()

	m.mu.Lock()
	entry := m.operations[operationID]
	if entry == nil {
		m.mu.Unlock()
		return
	}
	if entry.operation.State == OperationStateCancelling {
		m.mu.Unlock()
		m.finish(operationID, OperationResult{}, context.Canceled)
		return
	}
	if entry.operation.State != OperationStateQueued {
		m.mu.Unlock()
		return
	}
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		m.finish(operationID, OperationResult{}, err)
		return
	}

	previous := cloneOperation(entry.operation)
	entry.operation.State = OperationStateRunning
	entry.operation.StartedAt = m.clock()
	entry.operation.UpdatedAt = entry.operation.StartedAt
	if err := m.persistLocked(entry); err != nil {
		entry.operation = previous
		entry.operation.State = OperationStateNeedsReconciliation
		entry.operation.UpdatedAt = m.clock()
		entry.operation.Failure = NewServiceError(CodeUnavailable, "operation could not persist its running state", true, err)
		entry.cancel = nil
		_ = m.persistLocked(entry)
		m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
		m.closeSubscribersLocked(entry)
		m.mu.Unlock()
		return
	}
	m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
	operation := cloneOperation(entry.operation)
	prompt := entry.prompt
	m.mu.Unlock()

	result, runErr := m.executor.ExecuteOperation(ctx, operation, prompt, func(event Event) {
		if event.Type == "" {
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		current := m.operations[operationID]
		if current == nil || current.operation.State.IsTerminal() || m.closed {
			return
		}
		m.publishLocked(current, event)
	})
	m.finish(operationID, result, runErr)
}

func (m *OperationManager) finish(operationID string, result OperationResult, runErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.operations[operationID]
	if entry == nil || entry.operation.State.IsTerminal() {
		return
	}

	previous := cloneOperation(entry.operation)
	now := m.clock()
	entry.operation.UpdatedAt = now
	entry.operation.FinishedAt = now
	entry.operation.Result = nil
	entry.operation.Failure = nil
	switch {
	case runErr == nil:
		entry.operation.State = OperationStateSucceeded
		entry.operation.Result = &OperationResult{
			FinalMessage: result.FinalMessage,
			Warnings:     append([]string(nil), result.Warnings...),
		}
	case errors.Is(runErr, context.DeadlineExceeded):
		entry.operation.State = OperationStateFailed
		entry.operation.Failure = NewServiceError(CodeDeadlineExceeded, "operation deadline exceeded", true, runErr)
	case errors.Is(runErr, context.Canceled):
		entry.operation.State = OperationStateCancelled
		entry.operation.Failure = NewServiceError(CodeCancelled, "operation cancelled", false, runErr)
	default:
		entry.operation.State = OperationStateFailed
		entry.operation.Failure = serviceErrorFrom(runErr)
	}

	if err := m.persistLocked(entry); err != nil {
		entry.operation = previous
		entry.operation.State = OperationStateNeedsReconciliation
		entry.operation.UpdatedAt = now
		entry.operation.Failure = NewServiceError(CodeUnavailable, "operation outcome could not be durably recorded", true, err)
		_ = m.persistLocked(entry)
		m.publishLocked(entry, Event{Type: EventOperationUpdated, Operation: operationEventSnapshot(entry.operation)})
		m.closeSubscribersLocked(entry)
		entry.cancel = nil
		if m.activeBySession[entry.operation.SessionID] == operationID {
			m.activeBySession[entry.operation.SessionID] = operationID
		}
		return
	}

	entry.cancel = nil
	entry.prompt = ""
	if m.activeBySession[entry.operation.SessionID] == operationID {
		delete(m.activeBySession, entry.operation.SessionID)
	}
	eventType := EventOperationCompleted
	switch entry.operation.State {
	case OperationStateFailed:
		eventType = EventOperationFailed
	case OperationStateCancelled:
		eventType = EventOperationCancelled
	}
	m.publishLocked(entry, Event{Type: eventType, Operation: operationEventSnapshot(entry.operation)})
	m.closeSubscribersLocked(entry)
}

func (m *OperationManager) persistLocked(entry *operationEntry) error {
	record := operationJournalRecord{
		Version:            operationJournalVersion,
		IdempotencyKeyHash: entry.idempotencyHash,
		EventSequence:      entry.sequenceLimit,
		RequestFingerprint: entry.fingerprint,
		Operation:          cloneOperation(entry.operation),
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode operation journal record: %w", err)
	}
	if err := m.journal.AppendOperationRecord(entry.operation.SessionID, raw); err != nil {
		return fmt.Errorf("append operation journal record: %w", err)
	}
	return nil
}

func (m *OperationManager) publishLocked(entry *operationEntry, event Event) {
	if entry.sequence >= entry.sequenceLimit {
		previousLimit := entry.sequenceLimit
		entry.sequenceLimit = entry.sequence + operationSequenceBlock
		if err := m.persistLocked(entry); err != nil {
			entry.sequenceLimit = previousLimit
			m.closeSubscribersLocked(entry)
			return
		}
	}
	entry.sequence++
	entry.operation.EventCursor = entry.sequence
	event.Sequence = entry.sequence
	event.EventID = fmt.Sprintf("%s:%d", entry.operation.ID, entry.sequence)
	event.OperationID = entry.operation.ID
	event.SessionID = entry.operation.SessionID
	if event.OccurredAt.IsZero() {
		event.OccurredAt = m.clock()
	}
	if event.Tool != nil && event.Tool.OccurredAt.IsZero() {
		event.Tool.OccurredAt = event.OccurredAt
	}
	if event.Operation != nil {
		event.Operation.EventCursor = entry.sequence
		event.Operation = cloneOperationEventSnapshot(event.Operation)
	}

	entry.events = append(entry.events, cloneEvent(event))
	if len(entry.events) > m.eventSize {
		copy(entry.events, entry.events[len(entry.events)-m.eventSize:])
		entry.events = entry.events[:m.eventSize]
	}
	for subscriberID, subscriber := range entry.subscribers {
		if subscriber.closed {
			delete(entry.subscribers, subscriberID)
			continue
		}
		select {
		case subscriber.events <- cloneEvent(event):
		default:
			for {
				select {
				case <-subscriber.events:
				default:
					goto drained
				}
			}
		drained:
			overflow := Event{
				EventID:     fmt.Sprintf("%s:%d:overflow:%d", entry.operation.ID, event.Sequence, subscriberID),
				Sequence:    event.Sequence,
				OperationID: entry.operation.ID,
				SessionID:   entry.operation.SessionID,
				Type:        EventStreamOverflow,
				OccurredAt:  m.clock(),
			}
			subscriber.events <- overflow
			subscriber.closed = true
			close(subscriber.done)
			close(subscriber.events)
			delete(entry.subscribers, subscriberID)
		}
	}
}

func (m *OperationManager) removeSubscriber(operationID string, subscriberID uint64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.operations[operationID]
	if entry == nil {
		return
	}
	subscriber := entry.subscribers[subscriberID]
	if subscriber == nil || subscriber.closed {
		return
	}
	subscriber.closed = true
	delete(entry.subscribers, subscriberID)
	close(subscriber.done)
	close(subscriber.events)
}

func (m *OperationManager) closeSubscribersLocked(entry *operationEntry) {
	for subscriberID, subscriber := range entry.subscribers {
		if !subscriber.closed {
			subscriber.closed = true
			close(subscriber.done)
			close(subscriber.events)
		}
		delete(entry.subscribers, subscriberID)
	}
}

func (m *OperationManager) clock() time.Time {
	return m.now().UTC()
}

func requestFingerprint(request SubmitOperationRequest) string {
	// Preserve the original prompt fingerprint for ordinary submissions so
	// durable idempotency records written by older engine versions still match.
	value := request.SessionID + "\x00" + request.Prompt
	if request.RetryOfOperationID != "" {
		// Retry fingerprints use a distinct namespace and include the source
		// operation, so a retry can never alias a normal prompt submission.
		value = "coder-operation-retry-v1\x00" + value + "\x00" + request.RetryOfOperationID
	}
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func newOperationID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return "op_" + hex.EncodeToString(value), nil
}

func validateSessionID(value string) error {
	if len(value) != 24 {
		return errors.New("session ID must contain exactly 24 hexadecimal characters")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return errors.New("session ID must contain exactly 24 hexadecimal characters")
	}
	return nil
}

func validateOperationID(value string) error {
	if strings.TrimSpace(value) == "" || len(value) > 128 {
		return errors.New("operation ID must contain 1 to 128 bytes")
	}
	return validateNoControlCharacters("operation ID", value)
}

func validateIdempotencyKey(value string) error {
	if strings.TrimSpace(value) == "" || len(value) > maxIdempotencyKeyBytes {
		return fmt.Errorf("idempotency key must contain 1 to %d bytes", maxIdempotencyKeyBytes)
	}
	return validateNoControlCharacters("idempotency key", value)
}

func hashIdempotencyKey(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func validateIdempotencyKeyHash(value string) error {
	if len(value) != sha256.Size*2 {
		return errors.New("idempotency key hash has an invalid length")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return errors.New("idempotency key hash is not hexadecimal")
	}
	return nil
}

func validateNoControlCharacters(field, value string) error {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return fmt.Errorf("%s must not contain control characters", field)
		}
	}
	return nil
}

func validOperationState(state OperationState) bool {
	switch state {
	case OperationStateQueued, OperationStateRunning, OperationStateAwaitingApproval,
		OperationStateCancelling, OperationStateSucceeded, OperationStateFailed,
		OperationStateCancelled, OperationStateInterrupted, OperationStateNeedsReconciliation:
		return true
	default:
		return false
	}
}

func blocksSession(operation Operation) bool {
	if operation.State.IsTerminal() {
		return false
	}
	if operation.State == OperationStateInterrupted && hasSuccessfulReconciliation(operation) {
		return false
	}
	return true
}

func hasSuccessfulReconciliation(operation Operation) bool {
	if operation.Reconciliation == nil {
		return false
	}
	return operation.Reconciliation.State == RecoveryStateClean ||
		operation.Reconciliation.State == RecoveryStateRecovered
}

func serviceErrorFrom(err error) *ServiceError {
	var serviceErr *ServiceError
	if errors.As(err, &serviceErr) && serviceErr != nil {
		return &ServiceError{
			Code:      serviceErr.Code,
			Message:   serviceErr.Message,
			Retryable: serviceErr.Retryable,
			Cause:     err,
		}
	}
	return NewServiceError(CodeInternal, "operation execution failed", false, err)
}

func contextServiceError(err error) *ServiceError {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return NewServiceError(CodeDeadlineExceeded, "request deadline exceeded", true, err)
	case errors.Is(err, context.Canceled):
		return NewServiceError(CodeCancelled, "request was cancelled", false, err)
	default:
		return NewServiceError(CodeInternal, "request context failed", false, err)
	}
}

func invalidArgument(message string) *ServiceError {
	return NewServiceError(CodeInvalidArgument, message, false, nil)
}

func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func operationEventSnapshot(operation Operation) *OperationEventSnapshot {
	snapshot := &OperationEventSnapshot{
		EventCursor: operation.EventCursor,
		ID:          operation.ID,
		SessionID:   operation.SessionID,
		Kind:        operation.Kind,
		State:       operation.State,
		SubmittedAt: operation.SubmittedAt,
		StartedAt:   operation.StartedAt,
		UpdatedAt:   operation.UpdatedAt,
		FinishedAt:  operation.FinishedAt,
	}
	if operation.Result != nil {
		snapshot.Result = &OperationResultEventSnapshot{
			FinalMessage: operation.Result.FinalMessage,
			Warnings:     append([]string(nil), operation.Result.Warnings...),
		}
	}
	if operation.Failure != nil {
		snapshot.Failure = &ServiceErrorEventSnapshot{
			Code:      operation.Failure.Code,
			Message:   operation.Failure.Message,
			Retryable: operation.Failure.Retryable,
		}
	}
	if operation.Reconciliation != nil {
		snapshot.Reconciliation = &OperationReconciliationSnapshot{
			State:              operation.Reconciliation.State,
			UncertainToolNames: append([]string(nil), operation.Reconciliation.UncertainToolNames...),
			Warnings:           append([]string(nil), operation.Reconciliation.Warnings...),
			ReconciledAt:       operation.Reconciliation.ReconciledAt,
			Frontier:           cloneRecoveryFrontier(operation.Reconciliation.Frontier),
		}
	}
	return snapshot
}

func cloneOperationEventSnapshot(snapshot *OperationEventSnapshot) *OperationEventSnapshot {
	if snapshot == nil {
		return nil
	}
	clone := *snapshot
	if snapshot.Result != nil {
		result := *snapshot.Result
		result.Warnings = append([]string(nil), result.Warnings...)
		clone.Result = &result
	}
	if snapshot.Failure != nil {
		failure := *snapshot.Failure
		clone.Failure = &failure
	}
	if snapshot.Reconciliation != nil {
		reconciliation := *snapshot.Reconciliation
		reconciliation.UncertainToolNames = append([]string(nil), reconciliation.UncertainToolNames...)
		reconciliation.Warnings = append([]string(nil), reconciliation.Warnings...)
		reconciliation.Frontier = cloneRecoveryFrontier(snapshot.Reconciliation.Frontier)
		clone.Reconciliation = &reconciliation
	}
	return &clone
}

func cloneOperation(operation Operation) Operation {
	if operation.Result != nil {
		result := *operation.Result
		result.Warnings = append([]string(nil), result.Warnings...)
		operation.Result = &result
	}
	if operation.Failure != nil {
		failure := *operation.Failure
		operation.Failure = &failure
	}
	if operation.Reconciliation != nil {
		reconciliation := *operation.Reconciliation
		reconciliation.UncertainToolNames = append([]string(nil), reconciliation.UncertainToolNames...)
		reconciliation.Warnings = append([]string(nil), reconciliation.Warnings...)
		reconciliation.Frontier = cloneRecoveryFrontier(operation.Reconciliation.Frontier)
		operation.Reconciliation = &reconciliation
	}
	return operation
}

func cloneReconciliationPointer(reconciliation *OperationReconciliation) *OperationReconciliation {
	if reconciliation == nil {
		return nil
	}
	copy := *reconciliation
	copy.UncertainToolNames = append([]string(nil), reconciliation.UncertainToolNames...)
	copy.Warnings = append([]string(nil), reconciliation.Warnings...)
	copy.Frontier = cloneRecoveryFrontier(reconciliation.Frontier)
	return &copy
}

func cloneRecoveryFrontier(frontier *RecoveryFrontier) *RecoveryFrontier {
	if frontier == nil {
		return nil
	}
	copy := *frontier
	return &copy
}

func cloneEvent(event Event) Event {
	if event.Text != nil {
		value := *event.Text
		event.Text = &value
	}
	if event.Tool != nil {
		value := *event.Tool
		event.Tool = &value
	}
	if event.ToolOutput != nil {
		value := *event.ToolOutput
		event.ToolOutput = &value
	}
	if event.Handoff != nil {
		value := *event.Handoff
		event.Handoff = &value
	}
	if event.Approval != nil {
		value := *event.Approval
		event.Approval = &value
	}
	if event.Plan != nil {
		value := *event.Plan
		event.Plan = &value
	}
	if event.Progress != nil {
		value := *event.Progress
		event.Progress = &value
	}
	if event.Operation != nil {
		event.Operation = cloneOperationEventSnapshot(event.Operation)
	}
	return event
}
