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

	// ListSessionCheckpoints returns bounded metadata for immutable conversation
	// snapshots saved at successful, settled operation boundaries.
	ListSessionCheckpoints(ctx context.Context, request ListSessionCheckpointsRequest) (ListSessionCheckpointsResult, error)

	// RestoreSessionCheckpoint forks a new conversation generation from a
	// selected checkpoint. It does not roll back workspace or external effects.
	// ExpectedLastOperationID prevents restoring against a stale session view.
	RestoreSessionCheckpoint(ctx context.Context, request RestoreSessionCheckpointRequest) (RestoreSessionCheckpointResult, error)

	// AcknowledgeSessionCheckpointReview records the user's explicit review of
	// workspace and external state after restoring an earlier conversation.
	AcknowledgeSessionCheckpointReview(ctx context.Context, request AcknowledgeSessionCheckpointReviewRequest) (SessionRecovery, error)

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

	// ListOperations returns the newest bounded task snapshots in this workspace.
	// A SessionID filter limits the result to one durable conversation.
	ListOperations(ctx context.Context, request ListOperationsRequest) (ListOperationsResult, error)

	// PreviewTerminalOutput redacts and bounds text explicitly provided by the user.
	// The engine never reads terminal buffers or PTY output itself.
	PreviewTerminalOutput(ctx context.Context, request PreviewTerminalOutputRequest) (PreviewTerminalOutputResult, error)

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

	// GetPlanningSnapshot returns the current durable recommendation workflow and
	// implementation plan for a workspace session. Missing workflow/plan sections
	// are represented as nil; a missing session is CodeNotFound.
	GetPlanningSnapshot(ctx context.Context, request GetPlanningSnapshotRequest) (PlanningSnapshot, error)

	// DecideRecommendation persists an explicit decision for one pending design
	// recommendation. The request must include the workflow revision from the
	// reviewed snapshot; stale revisions return CodeConflict.
	DecideRecommendation(ctx context.Context, request DecideRecommendationRequest) (PlanningSnapshot, error)

	// DecidePlanApproval persists the explicit user decision for a proposed final
	// implementation plan against the reviewed workflow and plan revisions. This
	// is a separate gate from recommendation decisions.
	DecidePlanApproval(ctx context.Context, request DecidePlanApprovalRequest) (PlanningSnapshot, error)

	// AmendPlan applies a revisioned, audited change to an approved active or
	// paused plan. The request must identify the reviewed plan revision.
	// Completed work remains immutable and in-progress work requires checkpoint
	// notes before structural changes.
	AmendPlan(ctx context.Context, request AmendPlanRequest) (PlanningSnapshot, error)

	// SetPlanStatus changes an approved plan between active, paused and cancelled
	// states using the durable store's transition rules and the reviewed revision.
	SetPlanStatus(ctx context.Context, request SetPlanStatusRequest) (PlanningSnapshot, error)

	// RespondToApproval resolves one pending tool approval. Repeating the same
	// decision is idempotent; attempting to change an already recorded decision
	// returns CodeConflict.
	RespondToApproval(ctx context.Context, request ApprovalResponse) error

	// GetUsageReport returns bounded usage aggregates using the existing
	// usage repository and persisted pricing snapshots. Unknown pricing remains
	// distinct from a zero-cost request.
	GetUsageReport(ctx context.Context, filter UsageReportFilter) (UsageReport, error)

	// ExportUsageCSV returns bounded request metadata as CSV content and a
	// suggested filename. It never accepts or returns a filesystem path; the
	// native host owns the save destination.
	ExportUsageCSV(ctx context.Context, filter UsageReportFilter) (UsageCSVExport, error)

	// GetModelSnapshot returns the configured provider/model and safe availability
	// information for supported provider discovery endpoints.
	GetModelSnapshot(ctx context.Context) (ModelSnapshot, error)

	// SelectModel validates and activates a provider/model choice. Implementations
	// reject changes while an operation or approval is unresolved.
	SelectModel(ctx context.Context, request SelectModelRequest) (ModelSnapshot, error)

	// ListGitRepositories discovers repositories and linked worktrees under the
	// canonical workspace. Returned repository paths are workspace-relative.
	ListGitRepositories(ctx context.Context, request ListGitRepositoriesRequest) (ListGitRepositoriesResult, error)

	// GetGitStatus returns bounded branch and working-tree state for one repository.
	GetGitStatus(ctx context.Context, request GetGitStatusRequest) (GitStatus, error)

	// GetGitDiff returns a bounded staged or unstaged diff for one repository.
	GetGitDiff(ctx context.Context, request GetGitDiffRequest) (GitDiff, error)

	// StageGitPaths stages exact repository-relative paths after validating the
	// caller's status snapshot.
	StageGitPaths(ctx context.Context, request MutateGitPathsRequest) (GitMutationResult, error)

	// UnstageGitPaths removes selected paths from the index without discarding
	// their working-tree contents.
	UnstageGitPaths(ctx context.Context, request MutateGitPathsRequest) (GitMutationResult, error)

	// DiscardGitChanges restores one path's working-tree state only, guarded by
	// the exact diff snapshot the caller reviewed.
	DiscardGitChanges(ctx context.Context, request DiscardGitChangesRequest) (GitMutationResult, error)

	// CommitGitChanges commits the staged index only, guarded by its snapshot.
	CommitGitChanges(ctx context.Context, request CommitGitChangesRequest) (GitCommitResult, error)

	// ResetSoftGitCommit moves the branch back one commit while preserving the
	// index and working tree, guarded by HEAD, status and index snapshots.
	ResetSoftGitCommit(ctx context.Context, request ResetSoftGitCommitRequest) (GitMutationResult, error)

	// ListGitBranches returns bounded local/remote refs for a workspace repository.
	ListGitBranches(ctx context.Context, request ListGitBranchesRequest) (ListGitBranchesResult, error)

	// CreateGitBranch creates a local branch at the reviewed current HEAD.
	CreateGitBranch(ctx context.Context, request CreateGitBranchRequest) (GitBranchMutationResult, error)

	// SwitchGitBranch switches to an existing local branch without forcing or
	// discarding changes. Dirty worktree state requires explicit confirmation.
	SwitchGitBranch(ctx context.Context, request SwitchGitBranchRequest) (GitBranchMutationResult, error)

	// ListGitHistory returns bounded commit summaries using a stable snapshot cursor.
	ListGitHistory(ctx context.Context, request ListGitHistoryRequest) (ListGitHistoryResult, error)

	// Close stops accepting requests, cancels active operations, waits for
	// owned work to settle subject to ctx, and releases process resources.
	// It is safe to call more than once.
	Close(ctx context.Context) error
}
