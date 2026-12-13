package engine

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type contractFake struct{}

var _ EngineService = (*contractFake)(nil)

func (*contractFake) Start(context.Context) error { return nil }
func (*contractFake) Health(context.Context) (HealthSnapshot, error) {
	return HealthSnapshot{State: ServiceStateReady}, nil
}
func (*contractFake) ListSessions(context.Context) ([]Session, error) { return nil, nil }
func (*contractFake) GetSessionRecoverySnapshot(context.Context, GetSessionRecoverySnapshotRequest) (SessionRecoverySnapshot, error) {
	return SessionRecoverySnapshot{}, nil
}
func (*contractFake) CreateSession(context.Context, CreateSessionRequest) (Session, error) {
	return Session{}, nil
}
func (*contractFake) ResumeSession(context.Context, ResumeSessionRequest) (ResumeSessionResult, error) {
	return ResumeSessionResult{}, nil
}
func (*contractFake) ListSessionCheckpoints(context.Context, ListSessionCheckpointsRequest) (ListSessionCheckpointsResult, error) {
	return ListSessionCheckpointsResult{}, nil
}
func (*contractFake) RestoreSessionCheckpoint(context.Context, RestoreSessionCheckpointRequest) (RestoreSessionCheckpointResult, error) {
	return RestoreSessionCheckpointResult{}, nil
}
func (*contractFake) AcknowledgeSessionCheckpointReview(context.Context, AcknowledgeSessionCheckpointReviewRequest) (SessionRecovery, error) {
	return SessionRecovery{}, nil
}
func (*contractFake) CloseSession(context.Context, CloseSessionRequest) error { return nil }
func (*contractFake) SubmitOperation(context.Context, SubmitOperationRequest) (Operation, error) {
	return Operation{}, nil
}
func (*contractFake) GetOperation(context.Context, GetOperationRequest) (Operation, error) {
	return Operation{}, nil
}
func (*contractFake) ListOperations(context.Context, ListOperationsRequest) (ListOperationsResult, error) {
	return ListOperationsResult{Operations: []Operation{}}, nil
}
func (*contractFake) PreviewTerminalOutput(_ context.Context, request PreviewTerminalOutputRequest) (PreviewTerminalOutputResult, error) {
	return PreviewTerminalOutputResult{Preview: request.Text, OriginalBytes: len(request.Text)}, nil
}
func (*contractFake) ListPendingApprovals(context.Context, ListPendingApprovalsRequest) ([]Approval, error) {
	return nil, nil
}
func (*contractFake) CancelOperation(context.Context, CancelOperationRequest) (Operation, error) {
	return Operation{}, nil
}
func (*contractFake) ReconcileOperation(context.Context, ReconcileOperationRequest) (Operation, error) {
	return Operation{}, nil
}
func (*contractFake) SubscribeOperationEvents(context.Context, SubscribeOperationEventsRequest) (<-chan Event, error) {
	return nil, nil
}
func (*contractFake) GetPlanningSnapshot(context.Context, GetPlanningSnapshotRequest) (PlanningSnapshot, error) {
	return PlanningSnapshot{}, nil
}
func (*contractFake) DecideRecommendation(context.Context, DecideRecommendationRequest) (PlanningSnapshot, error) {
	return PlanningSnapshot{}, nil
}
func (*contractFake) DecidePlanApproval(context.Context, DecidePlanApprovalRequest) (PlanningSnapshot, error) {
	return PlanningSnapshot{}, nil
}
func (*contractFake) AmendPlan(context.Context, AmendPlanRequest) (PlanningSnapshot, error) {
	return PlanningSnapshot{}, nil
}
func (*contractFake) SetPlanStatus(context.Context, SetPlanStatusRequest) (PlanningSnapshot, error) {
	return PlanningSnapshot{}, nil
}
func (*contractFake) GetModelSnapshot(context.Context) (ModelSnapshot, error) {
	return ModelSnapshot{}, nil
}
func (*contractFake) GetUsageReport(context.Context, UsageReportFilter) (UsageReport, error) {
	return UsageReport{}, nil
}
func (*contractFake) ExportUsageCSV(context.Context, UsageReportFilter) (UsageCSVExport, error) {
	return UsageCSVExport{}, nil
}
func (*contractFake) SelectModel(context.Context, SelectModelRequest) (ModelSnapshot, error) {
	return ModelSnapshot{}, nil
}
func (*contractFake) ListGitRepositories(context.Context, ListGitRepositoriesRequest) (ListGitRepositoriesResult, error) {
	return ListGitRepositoriesResult{Repositories: []GitRepository{}}, nil
}
func (*contractFake) GetGitStatus(context.Context, GetGitStatusRequest) (GitStatus, error) {
	return GitStatus{Files: []GitFileStatus{}}, nil
}
func (*contractFake) GetGitDiff(context.Context, GetGitDiffRequest) (GitDiff, error) {
	return GitDiff{}, nil
}
func (*contractFake) StageGitPaths(context.Context, MutateGitPathsRequest) (GitMutationResult, error) {
	return GitMutationResult{}, nil
}
func (*contractFake) UnstageGitPaths(context.Context, MutateGitPathsRequest) (GitMutationResult, error) {
	return GitMutationResult{}, nil
}
func (*contractFake) DiscardGitChanges(context.Context, DiscardGitChangesRequest) (GitMutationResult, error) {
	return GitMutationResult{}, nil
}
func (*contractFake) CommitGitChanges(context.Context, CommitGitChangesRequest) (GitCommitResult, error) {
	return GitCommitResult{}, nil
}
func (*contractFake) ResetSoftGitCommit(context.Context, ResetSoftGitCommitRequest) (GitMutationResult, error) {
	return GitMutationResult{}, nil
}

func (*contractFake) ListGitBranches(context.Context, ListGitBranchesRequest) (ListGitBranchesResult, error) {
	return ListGitBranchesResult{}, nil
}
func (*contractFake) CreateGitBranch(context.Context, CreateGitBranchRequest) (GitBranchMutationResult, error) {
	return GitBranchMutationResult{}, nil
}
func (*contractFake) SwitchGitBranch(context.Context, SwitchGitBranchRequest) (GitBranchMutationResult, error) {
	return GitBranchMutationResult{}, nil
}
func (*contractFake) ListGitHistory(context.Context, ListGitHistoryRequest) (ListGitHistoryResult, error) {
	return ListGitHistoryResult{}, nil
}
func (*contractFake) RespondToApproval(context.Context, ApprovalResponse) error { return nil }
func (*contractFake) Close(context.Context) error                               { return nil }

func TestOperationStateTerminal(t *testing.T) {
	terminal := []OperationState{
		OperationStateSucceeded,
		OperationStateFailed,
		OperationStateCancelled,
	}
	for _, state := range terminal {
		if !state.IsTerminal() {
			t.Errorf("state %q should be terminal", state)
		}
	}

	nonTerminal := []OperationState{
		OperationStateQueued,
		OperationStateRunning,
		OperationStateAwaitingApproval,
		OperationStateCancelling,
		OperationStateInterrupted,
		OperationStateNeedsReconciliation,
	}
	for _, state := range nonTerminal {
		if state.IsTerminal() {
			t.Errorf("state %q should not be terminal", state)
		}
	}
}

func TestServiceErrorCodeSurvivesWrapping(t *testing.T) {
	cause := fmt.Errorf("socket closed")
	err := WrapServiceError(
		fmt.Errorf("request failed: %w", NewServiceError(CodeUnavailable, "engine unavailable", true, cause)),
		"submit operation",
	)
	if !IsCode(err, CodeUnavailable) {
		t.Fatalf("ErrorCodeOf(%v) did not preserve CodeUnavailable", err)
	}
	var serviceErr *ServiceError
	if !errors.As(err, &serviceErr) || !serviceErr.Retryable {
		t.Fatalf("retryability did not survive wrapping: %#v", serviceErr)
	}
}

func TestNewServiceErrorRetainsLocalCause(t *testing.T) {
	cause := fmt.Errorf("disk full")
	err := NewServiceError(CodeInternal, "persist operation", false, cause)
	if got := err.Unwrap(); got != cause {
		t.Fatalf("Unwrap() = %v, want %v", got, cause)
	}
}

func TestWrapServiceErrorNil(t *testing.T) {
	if err := WrapServiceError(nil, "submit operation"); err != nil {
		t.Fatalf("WrapServiceError(nil) = %v, want nil", err)
	}
}

func TestServiceTypesAreIndependentOfTransport(t *testing.T) {
	// The contract timestamps use standard Go values, not serialized protocol
	// fields. A transport adapter owns the wire encoding and versioning.
	entry := TranscriptEntry{Role: TranscriptRoleAssistant, Content: "ready", CreatedAt: time.Now()}
	if entry.Role != TranscriptRoleAssistant || entry.Content != "ready" {
		t.Fatalf("unexpected transcript entry: %#v", entry)
	}
}
