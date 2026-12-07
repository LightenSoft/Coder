// Package engine defines the transport-neutral contract exposed by Coder's
// local application engine. It deliberately depends only on Go context and
// engine-owned DTOs; host adapters translate this contract to terminal UI,
// sidecar IPC, or another transport.
package engine

import "context"

// EngineService is the host-facing application contract.
//
// Implementations must be safe for concurrent use. Start and Close are
// idempotent. Every method except Start, Health, and Close requires the service
// to be ready. A service accepts at most one active prompt operation per
// session; operations in different sessions may run concurrently.
//
// SubmitOperation uses its context only while validating and accepting the
// request. Once accepted, the operation is owned by the service lifecycle and
// is cancelled only by CancelOperation or service shutdown. This prevents a
// disconnected host from accidentally cancelling work that it already
// submitted.
//
// Returned values are snapshots owned by the caller. Implementations must not
// expose mutable internal maps, slices, or pointers that callers can mutate.
type EngineService interface {
	// Start initializes the service and makes it ready to accept requests.
	// Concurrent and repeated calls are safe; a successful call is idempotent.
	Start(ctx context.Context) error

	// Health returns the current lifecycle state and service activity.
	// It is available before Start and while the service is stopping.
	Health(ctx context.Context) (HealthSnapshot, error)

	// ListSessions returns the durable sessions belonging to this workspace,
	// newest first.
	ListSessions(ctx context.Context) ([]Session, error)

	// GetSessionRecoverySnapshot returns metadata and the last-known operation
	// state without loading a transcript or provider history.
	GetSessionRecoverySnapshot(ctx context.Context, request GetSessionRecoverySnapshotRequest) (SessionRecoverySnapshot, error)

	// CreateSession creates and activates a new durable logical session.
	CreateSession(ctx context.Context, request CreateSessionRequest) (Session, error)

	// ResumeSession activates an existing session, restores its visible
	// transcript, and reconciles its durable execution journal.
	ResumeSession(ctx context.Context, request ResumeSessionRequest) (ResumeSessionResult, error)

	// CloseSession deactivates a logical session but retains its transcript
	// and execution journal. It fails with CodeConflict while an operation is
	// still active for that session.
	CloseSession(ctx context.Context, request CloseSessionRequest) error

	// SubmitOperation accepts a prompt and returns its stable operation record.
	// IdempotencyKey is required: repeating the same key and request returns
	// the original operation; reusing the key with different input is a conflict.
	SubmitOperation(ctx context.Context, request SubmitOperationRequest) (Operation, error)

	// GetOperation returns the latest authoritative operation snapshot.
	GetOperation(ctx context.Context, request GetOperationRequest) (Operation, error)

	// ListPendingApprovals returns the currently unresolved approvals for an
	// operation. Hosts use it to recover after an event cursor expires.
	ListPendingApprovals(ctx context.Context, request ListPendingApprovalsRequest) ([]Approval, error)

	// CancelOperation requests cancellation. The returned state may be
	// cancelling; callers observe the terminal outcome with GetOperation or
	// operation events. Cancellation does not imply that external side effects
	// did not occur.
	CancelOperation(ctx context.Context, request CancelOperationRequest) (Operation, error)

	// ReconcileOperation recovers an operation after interruption using the
	// durable execution journal. It must never blindly replay a tool whose
	// handler may have started without a committed result.
	ReconcileOperation(ctx context.Context, request ReconcileOperationRequest) (Operation, error)

	// SubscribeOperationEvents returns events for one operation, optionally
	// resuming after a previously observed sequence. The channel closes on
	// terminal completion, context cancellation, service shutdown or overflow.
	// After overflow or process restart, callers refresh GetOperation and resume
	// from its EventCursor. Event cursors are scoped to one operation.
	SubscribeOperationEvents(ctx context.Context, request SubscribeOperationEventsRequest) (<-chan Event, error)

	// RespondToApproval resolves one pending tool approval. Repeating the same
	// decision is idempotent; attempting to change an already recorded decision
	// returns CodeConflict.
	RespondToApproval(ctx context.Context, request ApprovalResponse) error

	// Close stops accepting requests, cancels active operations, waits for
	// owned work to settle subject to ctx, and releases process resources.
	// It is safe to call more than once.
	Close(ctx context.Context) error
}
