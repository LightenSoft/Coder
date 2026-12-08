package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

var (
	ErrNotFound          = errors.New("approval request was not found")
	ErrConflict          = errors.New("approval request is no longer pending or has a different decision")
	ErrOperationMismatch = errors.New("approval request does not belong to the specified operation")
	ErrOperationInactive = errors.New("operation is no longer accepting approval decisions")
)

type RequestState string

const (
	RequestStatePending   RequestState = "pending"
	RequestStateApproved  RequestState = "approved"
	RequestStateRejected  RequestState = "rejected"
	RequestStateCancelled RequestState = "cancelled"
)

type Request struct {
	ID          string
	OperationID string
	SessionID   string
	Call        agentic.ToolUse
	RiskLevel   string
	RiskReason  string
	State       RequestState
	RequestedAt time.Time
	ResolvedAt  time.Time
	Reply       chan bool
}

type EventType string

const (
	EventRequested EventType = "requested"
	EventResolved  EventType = "resolved"
	EventCancelled EventType = "cancelled"
	EventGap       EventType = "event_gap"
)

type Event struct {
	Type    EventType
	Request Request
}

type operationScopeKey struct{}

type operationScope struct {
	operationID string
	sessionID   string
}

// WithOperationScope associates approval requests created by tools in ctx with
// the accepted engine operation and durable session that own the work.
func WithOperationScope(ctx context.Context, operationID, sessionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, operationScopeKey{}, operationScope{
		operationID: operationID,
		sessionID:   sessionID,
	})
}

func scopeFromContext(ctx context.Context) operationScope {
	if ctx == nil {
		return operationScope{}
	}
	scope, _ := ctx.Value(operationScopeKey{}).(operationScope)
	return scope
}

type requestRecord struct {
	request  Request
	approved bool
}

type subscriber struct {
	operationID string
	events      chan Event
}

// Broker coordinates explicit tool approvals. The legacy Requests channel is
// retained for the terminal UI; independent bounded subscriptions let engine
// hosts observe approval events without competing with that consumer.
type Broker struct {
	requests chan Request

	mu             sync.Mutex
	legacyConsumer bool
	records        map[string]*requestRecord
	subscribers    map[uint64]subscriber
	nextSubscriber uint64
}

const (
	defaultObserverBuffer = 64
	maxObserverBuffer     = 4096
	maxRememberedRequests = 4096
)

func NewBroker() *Broker {
	return &Broker{
		requests:    make(chan Request, 64),
		records:     make(map[string]*requestRecord),
		subscribers: make(map[uint64]subscriber),
	}
}

// Requests marks the legacy terminal UI as an active consumer. Headless hosts
// do not call this method, so approval requests never block waiting for a TUI.
func (b *Broker) Requests() <-chan Request {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	b.legacyConsumer = true
	b.mu.Unlock()
	return b.requests
}

func (b *Broker) Ask(ctx context.Context, call agentic.ToolUse) (bool, error) {
	return b.AskWithRisk(ctx, call, "", "")
}

// AskWithRisk requests explicit approval and includes the deterministic
// command-risk assessment in the UI request.
func (b *Broker) AskWithRisk(ctx context.Context, call agentic.ToolUse, riskLevel, riskReason string) (bool, error) {
	if b == nil {
		return false, errors.New("approval broker is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	// Agentic's ApprovalTool callback currently provides the tool name and
	// input but may omit ToolUse.ID. Restore the ID from the public invocation
	// metadata so the approval UI can correlate this request with lifecycle
	// and streamed-output events.
	if call.ID == "" {
		if current, ok := agentic.CurrentToolCall(ctx); ok && current.ID != "" && current.Name == call.Name {
			call.ID = current.ID
		}
	}
	id, err := newRequestID()
	if err != nil {
		return false, fmt.Errorf("generate approval request ID: %w", err)
	}
	scope := scopeFromContext(ctx)
	now := time.Now().UTC()
	req := Request{
		ID:          id,
		OperationID: scope.operationID,
		SessionID:   scope.sessionID,
		Call:        call,
		RiskLevel:   riskLevel,
		RiskReason:  riskReason,
		State:       RequestStatePending,
		RequestedAt: now,
		Reply:       make(chan bool, 1),
	}

	b.mu.Lock()
	b.records[id] = &requestRecord{request: req}
	legacyConsumer := b.legacyConsumer
	b.publishLocked(Event{Type: EventRequested, Request: req})
	b.pruneLocked()
	b.mu.Unlock()

	if legacyConsumer {
		select {
		case b.requests <- req:
		case <-ctx.Done():
			b.cancelRequest(id)
			return false, ctx.Err()
		}
	}

	select {
	case approved := <-req.Reply:
		return approved, nil
	case <-ctx.Done():
		b.cancelRequest(id)
		return false, ctx.Err()
	}
}

// Resolve is the compatibility entry point used by the terminal UI.
// ID-less requests are supported for legacy in-process callers that already
// hold the private reply channel. Engine hosts must use ResolveByID instead.
func (b *Broker) Resolve(req Request, approved bool) error {
	if req.ID == "" {
		if req.Reply == nil {
			return fmt.Errorf("approval request is no longer active")
		}
		select {
		case req.Reply <- approved:
			return nil
		default:
			return fmt.Errorf("approval request already resolved")
		}
	}
	return b.ResolveByID(context.Background(), req.ID, req.OperationID, approved)
}

// ResolveByID validates the opaque request ID and operation ownership before
// releasing a waiting tool. Repeating the same decision is idempotent.
func (b *Broker) ResolveByID(ctx context.Context, approvalID, operationID string, approved bool) error {
	return b.ResolveByIDWithPolicy(ctx, approvalID, operationID, approved, true)
}

// ResolveByIDWithPolicy optionally blocks a new decision after the owning
// operation has entered a state that no longer accepts approval changes.
// Already-recorded identical decisions remain idempotent.
func (b *Broker) ResolveByIDWithPolicy(ctx context.Context, approvalID, operationID string, approved, allowPending bool) error {
	if b == nil {
		return errors.New("approval broker is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	approvalID = strings.TrimSpace(approvalID)
	if approvalID == "" || len(approvalID) > 128 {
		return ErrNotFound
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	record := b.records[approvalID]
	if record == nil {
		return ErrNotFound
	}
	if record.request.OperationID != operationID {
		return ErrOperationMismatch
	}

	switch record.request.State {
	case RequestStateApproved:
		if approved {
			return nil
		}
		return ErrConflict
	case RequestStateRejected:
		if !approved {
			return nil
		}
		return ErrConflict
	case RequestStateCancelled:
		return ErrConflict
	case RequestStatePending:
		if !allowPending {
			return ErrOperationInactive
		}
	default:
		return ErrConflict
	}

	now := time.Now().UTC()
	if approved {
		record.request.State = RequestStateApproved
	} else {
		record.request.State = RequestStateRejected
	}
	record.request.ResolvedAt = now
	record.approved = approved
	select {
	case record.request.Reply <- approved:
	default:
		record.request.State = RequestStateCancelled
		record.request.ResolvedAt = now
		return ErrConflict
	}
	b.publishLocked(Event{Type: EventResolved, Request: record.request})
	b.pruneLocked()
	return nil
}

// Subscribe creates an independent bounded observer for one operation. Any
// currently pending requests are replayed before subsequent notifications.
func (b *Broker) Subscribe(operationID string, bufferSize int) (<-chan Event, func(), error) {
	if b == nil {
		return nil, nil, errors.New("approval broker is unavailable")
	}
	operationID = strings.TrimSpace(operationID)
	if operationID == "" || len(operationID) > 128 {
		return nil, nil, errors.New("valid operation ID is required")
	}
	if bufferSize <= 0 {
		bufferSize = defaultObserverBuffer
	}
	if bufferSize > maxObserverBuffer {
		return nil, nil, fmt.Errorf("approval observer buffer must not exceed %d", maxObserverBuffer)
	}

	ch := make(chan Event, bufferSize)
	b.mu.Lock()
	pending := 0
	for _, record := range b.records {
		if record.request.OperationID == operationID && record.request.State == RequestStatePending {
			pending++
		}
	}
	if pending > bufferSize {
		b.mu.Unlock()
		return nil, nil, errors.New("approval observer buffer is smaller than the pending approval set")
	}
	b.nextSubscriber++
	id := b.nextSubscriber
	b.subscribers[id] = subscriber{operationID: operationID, events: ch}
	for _, record := range b.records {
		if record.request.OperationID == operationID && record.request.State == RequestStatePending {
			ch <- Event{Type: EventRequested, Request: record.request}
		}
	}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if sub, ok := b.subscribers[id]; ok {
				delete(b.subscribers, id)
				close(sub.events)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe, nil
}

// PendingRequests returns detached snapshots of the currently pending requests
// for an operation. Internal reply channels are deliberately omitted.
func (b *Broker) PendingRequests(operationID string) []Request {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	requests := make([]Request, 0)
	for _, record := range b.records {
		if record.request.OperationID != operationID || record.request.State != RequestStatePending {
			continue
		}
		request := record.request
		request.Reply = nil
		requests = append(requests, request)
	}
	sort.Slice(requests, func(i, j int) bool {
		if requests[i].RequestedAt.Equal(requests[j].RequestedAt) {
			return requests[i].ID < requests[j].ID
		}
		return requests[i].RequestedAt.Before(requests[j].RequestedAt)
	})
	return requests
}

// PendingTotal reports the number of unresolved approval requests across all
// operations in the broker.
func (b *Broker) PendingTotal() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	for _, record := range b.records {
		if record.request.State == RequestStatePending {
			count++
		}
	}
	return count
}

// PendingCount reports how many approvals still block the specified operation.
func (b *Broker) PendingCount(operationID string) int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	count := 0
	for _, record := range b.records {
		if record.request.OperationID == operationID && record.request.State == RequestStatePending {
			count++
		}
	}
	return count
}

func (b *Broker) cancelRequest(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	record := b.records[id]
	if record == nil || record.request.State != RequestStatePending {
		return
	}
	record.request.State = RequestStateCancelled
	record.request.ResolvedAt = time.Now().UTC()
	b.publishLocked(Event{Type: EventCancelled, Request: record.request})
	b.pruneLocked()
}

func (b *Broker) publishLocked(event Event) {
	for id, sub := range b.subscribers {
		if sub.operationID != event.Request.OperationID {
			continue
		}
		select {
		case sub.events <- event:
		default:
			for {
				select {
				case <-sub.events:
				default:
					goto drained
				}
			}
		drained:
			sub.events <- Event{Type: EventGap, Request: Request{OperationID: sub.operationID}}
			close(sub.events)
			delete(b.subscribers, id)
		}
	}
}

func (b *Broker) pruneLocked() {
	for len(b.records) > maxRememberedRequests {
		oldestID := ""
		var oldest time.Time
		for id, record := range b.records {
			if record.request.State == RequestStatePending {
				continue
			}
			if oldestID == "" || record.request.ResolvedAt.Before(oldest) {
				oldestID = id
				oldest = record.request.ResolvedAt
			}
		}
		if oldestID == "" {
			return
		}
		delete(b.records, oldestID)
	}
}

func newRequestID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
