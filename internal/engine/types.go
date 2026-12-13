package engine

import "time"

// ServiceState describes the lifecycle of an EngineService.
type ServiceState string

const (
	ServiceStateStarting ServiceState = "starting"
	ServiceStateReady    ServiceState = "ready"
	ServiceStateDegraded ServiceState = "degraded"
	ServiceStateStopping ServiceState = "stopping"
	ServiceStateStopped  ServiceState = "stopped"
	ServiceStateFailed   ServiceState = "failed"
)

// HealthSnapshot is a point-in-time view of engine readiness.
type HealthSnapshot struct {
	State                ServiceState `json:"state"`
	Version              string       `json:"version"`
	Workspace            string       `json:"workspace"`
	StartedAt            time.Time    `json:"started_at"`
	ActiveOperationCount int          `json:"active_operation_count"`
}

// SessionState is the activation state of a durable logical session.
type SessionState string

const (
	SessionStateActive   SessionState = "active"
	SessionStateInactive SessionState = "inactive"
)

// Session is a transport-neutral summary of a durable workspace session.
type Session struct {
	ID            string                    `json:"id"`
	Title         string                    `json:"title,omitempty"`
	Workspace     string                    `json:"workspace"`
	Model         string                    `json:"model,omitempty"`
	State         SessionState              `json:"state"`
	CreatedAt     time.Time                 `json:"created_at"`
	LastOperation *SessionOperationSnapshot `json:"last_operation,omitempty"`
}

// SessionOperationSnapshot is a compact, safe summary of the last operation
// associated with a session. It deliberately excludes the prompt, provider
// history, local error causes, and tool arguments.
type SessionOperationSnapshot struct {
	EventCursor    uint64                           `json:"event_cursor"`
	ID             string                           `json:"id"`
	State          OperationState                   `json:"state"`
	SubmittedAt    time.Time                        `json:"submitted_at"`
	StartedAt      time.Time                        `json:"started_at,omitempty"`
	UpdatedAt      time.Time                        `json:"updated_at"`
	FinishedAt     time.Time                        `json:"finished_at,omitempty"`
	Reconciliation *OperationReconciliationSnapshot `json:"reconciliation,omitempty"`
}

// SessionRecoverySnapshot is a metadata-only view used to refresh a session
// after reconnect. Transcript and provider history are returned only by the
// explicit ResumeSession operation.
type SessionRecoverySnapshot struct {
	Session  Session         `json:"session"`
	Recovery SessionRecovery `json:"recovery"`
}

// TranscriptRole identifies the author of a visible transcript entry.
type TranscriptRole string

const (
	TranscriptRoleUser      TranscriptRole = "user"
	TranscriptRoleAssistant TranscriptRole = "assistant"
)

// TranscriptEntry is a user-visible message, not provider protocol history.
type TranscriptEntry struct {
	Role      TranscriptRole `json:"role"`
	Content   string         `json:"content"`
	CreatedAt time.Time      `json:"created_at"`
}

// RecoveryState describes the outcome of restoring a session's execution
// journal. A needs-attention result means one or more tool effects are unknown.
type RecoveryState string

const (
	RecoveryStateUnknown        RecoveryState = "unknown"
	RecoveryStateClean          RecoveryState = "clean"
	RecoveryStateRecovered      RecoveryState = "recovered"
	RecoveryStateNeedsAttention RecoveryState = "needs_attention"
)

// RecoveryAction is a safe next step presented by the engine for a session.
// Actions remain advisory: the corresponding EngineService method validates
// session ownership and current operation state again before changing anything.
type RecoveryAction string

const (
	RecoveryActionResumeSession      RecoveryAction = "resume_session"
	RecoveryActionReconcileOperation RecoveryAction = "reconcile_operation"
	RecoveryActionContinueSession    RecoveryAction = "continue_session"
	RecoveryActionWaitForOperation   RecoveryAction = "wait_for_operation"
	RecoveryActionInspectOnly        RecoveryAction = "inspect_only"
)

// RecoveryFrontier describes the latest durable Agentic journal frontier.
// It is metadata only; it is not a rewindable or user-selectable checkpoint.
type RecoveryFrontier struct {
	JournalCursor                uint64 `json:"journal_cursor"`
	SessionState                 string `json:"session_state,omitempty"`
	RunID                        string `json:"run_id,omitempty"`
	PendingInputCount            int    `json:"pending_input_count"`
	SuspensionID                 string `json:"suspension_id,omitempty"`
	SuspensionKind               string `json:"suspension_kind,omitempty"`
	CheckpointSelectionSupported bool   `json:"checkpoint_selection_supported"`
	CheckpointSelectionReason    string `json:"checkpoint_selection_reason,omitempty"`
}

// SessionRecovery reports what happened while restoring a durable session.
type SessionRecovery struct {
	State                RecoveryState     `json:"state"`
	UncertainToolNames   []string          `json:"uncertain_tool_names,omitempty"`
	Warnings             []string          `json:"warnings,omitempty"`
	RecoveredAt          time.Time         `json:"recovered_at,omitempty"`
	Frontier             *RecoveryFrontier `json:"frontier,omitempty"`
	AvailableActions     []RecoveryAction  `json:"available_actions,omitempty"`
	RequiresReview       bool              `json:"requires_review,omitempty"`
	RestoredCheckpointID string            `json:"restored_checkpoint_id,omitempty"`
}

// ResumeSessionRequest identifies the durable session to activate.
type ResumeSessionRequest struct {
	SessionID string `json:"session_id"`
}

// GetSessionRecoverySnapshotRequest identifies the session whose metadata and
// last-known operation state should be refreshed after reconnect.
type GetSessionRecoverySnapshotRequest struct {
	SessionID string `json:"session_id"`
}

// ResumeSessionResult contains the restored session and its visible transcript.
type ResumeSessionResult struct {
	Session    Session           `json:"session"`
	Transcript []TranscriptEntry `json:"transcript"`
	Recovery   SessionRecovery   `json:"recovery"`
}

// SessionCheckpoint is metadata for an immutable saved conversation context.
// It does not represent a workspace-filesystem or external-system snapshot.
type SessionCheckpoint struct {
	ID                 string    `json:"id"`
	SessionID          string    `json:"session_id"`
	OperationID        string    `json:"operation_id"`
	CreatedAt          time.Time `json:"created_at"`
	JournalCursor      uint64    `json:"journal_cursor"`
	MessageCount       int       `json:"message_count"`
	TranscriptMessages int       `json:"transcript_messages"`
}

type ListSessionCheckpointsRequest struct {
	SessionID string
}

type ListSessionCheckpointsResult struct {
	SessionID   string              `json:"session_id"`
	Checkpoints []SessionCheckpoint `json:"checkpoints"`
	HasMore     bool                `json:"has_more"`
}

type RestoreSessionCheckpointRequest struct {
	SessionID               string
	CheckpointID            string
	ExpectedLastOperationID string
}

type RestoreSessionCheckpointResult struct {
	Session    Session           `json:"session"`
	Transcript []TranscriptEntry `json:"transcript"`
	Recovery   SessionRecovery   `json:"recovery"`
	Checkpoint SessionCheckpoint `json:"checkpoint"`
}

type AcknowledgeSessionCheckpointReviewRequest struct {
	SessionID    string
	CheckpointID string
}

// CreateSessionRequest optionally selects the model recorded for the new
// session. An empty Model asks the service to use its configured default.
type CreateSessionRequest struct {
	Model string
}

// CloseSessionRequest identifies the logical session to deactivate.
type CloseSessionRequest struct {
	SessionID string
}

// OperationKind identifies the kind of work submitted to the engine.
type OperationKind string

const (
	OperationKindPrompt OperationKind = "prompt"
)

// OperationState is the lifecycle state of an accepted operation.
type OperationState string

const (
	OperationStateQueued              OperationState = "queued"
	OperationStateRunning             OperationState = "running"
	OperationStateAwaitingApproval    OperationState = "awaiting_approval"
	OperationStateCancelling          OperationState = "cancelling"
	OperationStateSucceeded           OperationState = "succeeded"
	OperationStateFailed              OperationState = "failed"
	OperationStateCancelled           OperationState = "cancelled"
	OperationStateInterrupted         OperationState = "interrupted"
	OperationStateNeedsReconciliation OperationState = "needs_reconciliation"
)

// IsTerminal reports whether the operation has reached a final state.
func (s OperationState) IsTerminal() bool {
	switch s {
	case OperationStateSucceeded, OperationStateFailed, OperationStateCancelled:
		return true
	default:
		return false
	}
}

// SubmitOperationRequest accepts a user prompt for an active session.
// IdempotencyKey is mandatory and scoped to the service workspace.
type SubmitOperationRequest struct {
	SessionID          string
	IdempotencyKey     string
	Prompt             string
	RetryOfOperationID string
}

// GetOperationRequest identifies an operation whose latest snapshot is wanted.
type GetOperationRequest struct {
	OperationID string
}

// ListPendingApprovalsRequest identifies the operation whose unresolved
// approval requests should be returned after host reconnect or event loss.
type ListPendingApprovalsRequest struct {
	OperationID string
}

// CancelOperationRequest identifies an operation to cancel.
type CancelOperationRequest struct {
	OperationID string
}

// ReconcileOperationRequest identifies an interrupted operation to recover.
type ReconcileOperationRequest struct {
	OperationID string
}

// OperationResult is the successful, user-visible completion of an operation.
type OperationResult struct {
	FinalMessage string
	Warnings     []string
}

// OperationReconciliation records the outcome of durable recovery.
type OperationReconciliation struct {
	State              RecoveryState
	UncertainToolNames []string
	Warnings           []string
	ReconciledAt       time.Time
	Frontier           *RecoveryFrontier `json:"frontier,omitempty"`
}

// Operation is the authoritative snapshot for one accepted request. It excludes
// the original prompt and provider-specific history. EventCursor
// is the latest safe resume cursor; it may jump forward after a process restart
// because sequence ranges are reserved durably before they are used.
type Operation struct {
	EventCursor        uint64
	ID                 string
	SessionID          string
	Kind               OperationKind
	State              OperationState
	SubmittedAt        time.Time
	StartedAt          time.Time
	UpdatedAt          time.Time
	FinishedAt         time.Time
	Result             *OperationResult
	Failure            *ServiceError
	Reconciliation     *OperationReconciliation
	RetryOfOperationID string
}

// ListOperationsRequest returns recent operations for the workspace, optionally
// scoped to one durable session. A zero limit uses the default bounded page.
type ListOperationsRequest struct {
	SessionID string
	Limit     int
}

// ListOperationsResult contains safe operation snapshots; prompts and provider
// history are never included. Truncated reports that older tasks were omitted.
type ListOperationsResult struct {
	Operations []Operation `json:"operations"`
	Truncated  bool        `json:"truncated"`
}

// PreviewTerminalOutputRequest contains only text explicitly selected by the user.
type PreviewTerminalOutputRequest struct {
	Text string
}

// PreviewTerminalOutputResult is the redacted, bounded text shown for user review.
type PreviewTerminalOutputResult struct {
	Preview       string `json:"preview"`
	OriginalBytes int    `json:"original_bytes"`
	Truncated     bool   `json:"truncated"`
}

// TextChannel distinguishes the final assistant response, transient provider
// thinking previews, and user-visible progress narration. Only assistant text
// is durable transcript data.
type TextChannel string

const (
	TextChannelAssistant TextChannel = "assistant"
	TextChannelThinking  TextChannel = "thinking"
	TextChannelNarration TextChannel = "narration"
)

// TextDelta carries an incremental text fragment for a running operation.
type TextDelta struct {
	Channel TextChannel `json:"channel"`
	Text    string      `json:"text"`
}

// ToolActivityState is a presentation-neutral tool lifecycle state.
type ToolActivityState string

const (
	ToolActivityPlanned           ToolActivityState = "planned"
	ToolActivityResultCommitted   ToolActivityState = "result_committed"
	ToolActivityExecutionFinished ToolActivityState = "execution_finished"
	ToolActivityStarted           ToolActivityState = "started"
	ToolActivityCompleted         ToolActivityState = "completed"
	ToolActivityFailed            ToolActivityState = "failed"
	ToolActivitySuspended         ToolActivityState = "suspended"
)

// TerminalHandoffProposal is a validated command suggestion. It is never executable
// until the user reviews it and explicitly places it in an interactive terminal.
type TerminalHandoffProposal struct {
	ID               string    `json:"id"`
	CallID           string    `json:"call_id"`
	Command          string    `json:"command"`
	WorkingDirectory string    `json:"working_directory"`
	CreatedAt        time.Time `json:"created_at"`
}

// ToolOutputDelta is a redacted, bounded incremental output segment for one tool call.
type ToolOutputDelta struct {
	CallID     string    `json:"call_id"`
	Name       string    `json:"name"`
	Attempt    int       `json:"attempt,omitempty"`
	Text       string    `json:"text"`
	OccurredAt time.Time `json:"occurred_at"`
}

// ToolActivity is a bounded, presentation-safe view of a tool invocation.
// Arguments are a redacted preview; raw tool inputs remain inside the engine.
type ToolActivity struct {
	CallID           string            `json:"call_id"`
	Name             string            `json:"name"`
	Attempt          int               `json:"attempt,omitempty"`
	State            ToolActivityState `json:"state"`
	ArgumentsPreview string            `json:"arguments_preview,omitempty"`
	// Output is redacted, bounded text. OutputBytes is the byte length of the
	// full redacted text before preview truncation.
	Output          string    `json:"output,omitempty"`
	OutputBytes     int       `json:"output_bytes,omitempty"`
	OutputTruncated bool      `json:"output_truncated,omitempty"`
	ResultPreview   string    `json:"result_preview,omitempty"`
	Error           string    `json:"error,omitempty"`
	Succeeded       bool      `json:"succeeded"`
	OccurredAt      time.Time `json:"occurred_at"`
}

// ApprovalState is the state of an approval request.
type ApprovalState string

const (
	ApprovalStatePending  ApprovalState = "pending"
	ApprovalStateApproved ApprovalState = "approved"
	ApprovalStateRejected ApprovalState = "rejected"
)

// Approval is a host-facing approval request, without internal reply channels
// or Agentic tool types.
type Approval struct {
	ID               string        `json:"id"`
	OperationID      string        `json:"operation_id"`
	ToolCallID       string        `json:"tool_call_id"`
	ToolName         string        `json:"tool_name"`
	ArgumentsPreview string        `json:"arguments_preview,omitempty"`
	RiskLevel        string        `json:"risk_level,omitempty"`
	RiskReason       string        `json:"risk_reason,omitempty"`
	State            ApprovalState `json:"state"`
	RequestedAt      time.Time     `json:"requested_at"`
	ResolvedAt       time.Time     `json:"resolved_at,omitempty"`
}

// ApprovalDecision is the user's explicit decision for a pending approval.
type ApprovalDecision string

const (
	ApprovalDecisionApprove ApprovalDecision = "approve"
	ApprovalDecisionReject  ApprovalDecision = "reject"
)

// ApprovalResponse resolves one approval request. OperationID binds the
// response to the operation that owns the pending approval.
type ApprovalResponse struct {
	ApprovalID  string           `json:"approval_id"`
	OperationID string           `json:"operation_id"`
	Decision    ApprovalDecision `json:"decision"`
}

// PlanUpdate is a notification that a durable plan or planning workflow changed.
// Consumers should reload durable plan details rather than treating this as the
// source of truth.
type PlanUpdate struct {
	SessionID        string `json:"session_id"`
	Revision         int    `json:"revision,omitempty"`
	Status           string `json:"status,omitempty"`
	WorkflowRevision int    `json:"workflow_revision,omitempty"`
	WorkflowStage    string `json:"workflow_stage,omitempty"`
}

// ProgressPhase is a renderer-independent execution milestone.
type ProgressPhase string

const (
	ProgressRunCompleted            ProgressPhase = "run_completed"
	ProgressRunFailed               ProgressPhase = "run_failed"
	ProgressActivityGap             ProgressPhase = "activity_gap"
	ProgressPlanSnapshotUnavailable ProgressPhase = "plan_snapshot_unavailable"
)

// ExecutionProgress carries a bounded milestone, not a live UI presentation
// model. Operation state remains authoritative for terminal success/failure.
type ExecutionProgress struct {
	Phase        ProgressPhase `json:"phase"`
	Message      string        `json:"message,omitempty"`
	FinishReason string        `json:"finish_reason,omitempty"`
}

// OperationEventSnapshot is the wire-safe projection of an operation. It is
// intentionally separate from Operation, whose JSON representation is part of
// the durable journal format owned by the operation manager.
type OperationEventSnapshot struct {
	EventCursor    uint64                           `json:"event_cursor"`
	ID             string                           `json:"id"`
	SessionID      string                           `json:"session_id"`
	Kind           OperationKind                    `json:"kind"`
	State          OperationState                   `json:"state"`
	SubmittedAt    time.Time                        `json:"submitted_at"`
	StartedAt      time.Time                        `json:"started_at"`
	UpdatedAt      time.Time                        `json:"updated_at"`
	FinishedAt     time.Time                        `json:"finished_at"`
	Result         *OperationResultEventSnapshot    `json:"result,omitempty"`
	Failure        *ServiceErrorEventSnapshot       `json:"failure,omitempty"`
	Reconciliation *OperationReconciliationSnapshot `json:"reconciliation,omitempty"`
}

type OperationResultEventSnapshot struct {
	FinalMessage string   `json:"final_message"`
	Warnings     []string `json:"warnings,omitempty"`
}

type ServiceErrorEventSnapshot struct {
	Code      ErrorCode `json:"code"`
	Message   string    `json:"message"`
	Retryable bool      `json:"retryable"`
}

type OperationReconciliationSnapshot struct {
	State              RecoveryState     `json:"state"`
	UncertainToolNames []string          `json:"uncertain_tool_names,omitempty"`
	Warnings           []string          `json:"warnings,omitempty"`
	ReconciledAt       time.Time         `json:"reconciled_at"`
	Frontier           *RecoveryFrontier `json:"frontier,omitempty"`
}

// EventType identifies the payload carried by an operation event.
type EventType string

const (
	EventAssistantDelta          EventType = "assistant.delta"
	EventThinkingDelta           EventType = "thinking.delta"
	EventNarrationDelta          EventType = "narration.delta"
	EventToolActivity            EventType = "tool.activity"
	EventToolResultCommitted     EventType = "tool.result_committed"
	EventToolOutputDelta         EventType = "tool.output.delta"
	EventTerminalHandoffProposed EventType = "terminal.handoff.proposed"
	EventExecutionProgress       EventType = "execution.progress"
	EventObservationGap          EventType = "observation.gap"
	EventApprovalRequested       EventType = "approval.requested"
	EventApprovalResolved        EventType = "approval.resolved"
	EventPlanUpdated             EventType = "plan.updated"
	EventOperationUpdated        EventType = "operation.updated"
	EventOperationCompleted      EventType = "operation.completed"
	EventOperationFailed         EventType = "operation.failed"
	EventOperationCancelled      EventType = "operation.cancelled"
	EventOperationInterrupted    EventType = "operation.interrupted"
	EventStreamOverflow          EventType = "stream.overflow" // Subscriber must refresh its operation snapshot.
)

// Event is a typed notification associated with one operation. Sequence is
// monotonically increasing within that operation; it is not a global cursor.
// Event payload fields are mutually exclusive and selected by Type.
type Event struct {
	EventID     string    `json:"event_id"`
	Sequence    uint64    `json:"sequence"`
	OperationID string    `json:"operation_id"`
	SessionID   string    `json:"session_id"`
	Type        EventType `json:"type"`
	OccurredAt  time.Time `json:"occurred_at"`

	Text       *TextDelta               `json:"text,omitempty"`
	Tool       *ToolActivity            `json:"tool,omitempty"`
	ToolOutput *ToolOutputDelta         `json:"tool_output,omitempty"`
	Handoff    *TerminalHandoffProposal `json:"handoff,omitempty"`
	Approval   *Approval                `json:"approval,omitempty"`
	Plan       *PlanUpdate              `json:"plan,omitempty"`
	Progress   *ExecutionProgress       `json:"progress,omitempty"`
	Operation  *OperationEventSnapshot  `json:"operation,omitempty"`
}

// SubscribeOperationEventsRequest subscribes to one operation. Events with a
// sequence greater than AfterSequence are delivered. A cursor that has fallen
// outside the implementation's retained event window returns CodeCursorExpired.
type SubscribeOperationEventsRequest struct {
	OperationID   string
	AfterSequence uint64
}
