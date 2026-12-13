package headless

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/protocol"
)

type dispatcherStub struct {
	engine.EngineService
	listFn                  func(context.Context) ([]engine.Session, error)
	listOperationsFn        func(context.Context, engine.ListOperationsRequest) (engine.ListOperationsResult, error)
	previewTerminalOutputFn func(context.Context, engine.PreviewTerminalOutputRequest) (engine.PreviewTerminalOutputResult, error)
	checkpointsFn           func(context.Context, engine.ListSessionCheckpointsRequest) (engine.ListSessionCheckpointsResult, error)
	restoreCheckpointFn     func(context.Context, engine.RestoreSessionCheckpointRequest) (engine.RestoreSessionCheckpointResult, error)
	ackCheckpointReviewFn   func(context.Context, engine.AcknowledgeSessionCheckpointReviewRequest) (engine.SessionRecovery, error)
	submitFn                func(context.Context, engine.SubmitOperationRequest) (engine.Operation, error)
	respondFn               func(context.Context, engine.ApprovalResponse) error
	subscribeFn             func(context.Context, engine.SubscribeOperationEventsRequest) (<-chan engine.Event, error)
	createFn                func(context.Context, engine.CreateSessionRequest) (engine.Session, error)
	healthFn                func(context.Context) (engine.HealthSnapshot, error)
	modelSnapshotFn         func(context.Context) (engine.ModelSnapshot, error)
	selectModelFn           func(context.Context, engine.SelectModelRequest) (engine.ModelSnapshot, error)
	usageReportFn           func(context.Context, engine.UsageReportFilter) (engine.UsageReport, error)
	usageExportFn           func(context.Context, engine.UsageReportFilter) (engine.UsageCSVExport, error)
	gitRepositoriesFn       func(context.Context, engine.ListGitRepositoriesRequest) (engine.ListGitRepositoriesResult, error)
	gitStatusFn             func(context.Context, engine.GetGitStatusRequest) (engine.GitStatus, error)
	gitDiffFn               func(context.Context, engine.GetGitDiffRequest) (engine.GitDiff, error)
	gitStageFn              func(context.Context, engine.MutateGitPathsRequest) (engine.GitMutationResult, error)
	gitUnstageFn            func(context.Context, engine.MutateGitPathsRequest) (engine.GitMutationResult, error)
	gitDiscardFn            func(context.Context, engine.DiscardGitChangesRequest) (engine.GitMutationResult, error)
	gitCommitFn             func(context.Context, engine.CommitGitChangesRequest) (engine.GitCommitResult, error)
	gitResetSoftFn          func(context.Context, engine.ResetSoftGitCommitRequest) (engine.GitMutationResult, error)
}

func (s *dispatcherStub) Health(ctx context.Context) (engine.HealthSnapshot, error) {
	if s.healthFn != nil {
		return s.healthFn(ctx)
	}
	return engine.HealthSnapshot{State: engine.ServiceStateReady}, nil
}

func (s *dispatcherStub) ListSessions(ctx context.Context) ([]engine.Session, error) {
	if s.listFn != nil {
		return s.listFn(ctx)
	}
	return []engine.Session{}, nil
}
func (s *dispatcherStub) ListSessionCheckpoints(ctx context.Context, r engine.ListSessionCheckpointsRequest) (engine.ListSessionCheckpointsResult, error) {
	if s.checkpointsFn != nil {
		return s.checkpointsFn(ctx, r)
	}
	return engine.ListSessionCheckpointsResult{}, nil
}
func (s *dispatcherStub) RestoreSessionCheckpoint(ctx context.Context, r engine.RestoreSessionCheckpointRequest) (engine.RestoreSessionCheckpointResult, error) {
	if s.restoreCheckpointFn != nil {
		return s.restoreCheckpointFn(ctx, r)
	}
	return engine.RestoreSessionCheckpointResult{}, nil
}
func (s *dispatcherStub) AcknowledgeSessionCheckpointReview(ctx context.Context, r engine.AcknowledgeSessionCheckpointReviewRequest) (engine.SessionRecovery, error) {
	if s.ackCheckpointReviewFn != nil {
		return s.ackCheckpointReviewFn(ctx, r)
	}
	return engine.SessionRecovery{}, nil
}

func (s *dispatcherStub) CreateSession(ctx context.Context, r engine.CreateSessionRequest) (engine.Session, error) {
	if s.createFn != nil {
		return s.createFn(ctx, r)
	}
	return engine.Session{}, nil
}
func (s *dispatcherStub) PreviewTerminalOutput(ctx context.Context, r engine.PreviewTerminalOutputRequest) (engine.PreviewTerminalOutputResult, error) {
	if s.previewTerminalOutputFn != nil {
		return s.previewTerminalOutputFn(ctx, r)
	}
	return engine.PreviewTerminalOutputResult{Preview: r.Text, OriginalBytes: len(r.Text)}, nil
}

func (s *dispatcherStub) ListOperations(ctx context.Context, r engine.ListOperationsRequest) (engine.ListOperationsResult, error) {
	if s.listOperationsFn != nil {
		return s.listOperationsFn(ctx, r)
	}
	return engine.ListOperationsResult{Operations: []engine.Operation{}}, nil
}

func (s *dispatcherStub) SubmitOperation(ctx context.Context, r engine.SubmitOperationRequest) (engine.Operation, error) {
	if s.submitFn != nil {
		return s.submitFn(ctx, r)
	}
	return engine.Operation{}, nil
}
func (s *dispatcherStub) RespondToApproval(ctx context.Context, r engine.ApprovalResponse) error {
	if s.respondFn != nil {
		return s.respondFn(ctx, r)
	}
	return nil
}
func (s *dispatcherStub) GetModelSnapshot(ctx context.Context) (engine.ModelSnapshot, error) {
	if s.modelSnapshotFn != nil {
		return s.modelSnapshotFn(ctx)
	}
	return engine.ModelSnapshot{}, nil
}
func (s *dispatcherStub) SelectModel(ctx context.Context, r engine.SelectModelRequest) (engine.ModelSnapshot, error) {
	if s.selectModelFn != nil {
		return s.selectModelFn(ctx, r)
	}
	return engine.ModelSnapshot{}, nil
}

func (s *dispatcherStub) GetUsageReport(ctx context.Context, filter engine.UsageReportFilter) (engine.UsageReport, error) {
	if s.usageReportFn != nil {
		return s.usageReportFn(ctx, filter)
	}
	return engine.UsageReport{}, nil
}
func (s *dispatcherStub) ExportUsageCSV(ctx context.Context, filter engine.UsageReportFilter) (engine.UsageCSVExport, error) {
	if s.usageExportFn != nil {
		return s.usageExportFn(ctx, filter)
	}
	return engine.UsageCSVExport{}, nil
}

func (s *dispatcherStub) ListGitRepositories(ctx context.Context, request engine.ListGitRepositoriesRequest) (engine.ListGitRepositoriesResult, error) {
	if s.gitRepositoriesFn != nil {
		return s.gitRepositoriesFn(ctx, request)
	}
	return engine.ListGitRepositoriesResult{Repositories: []engine.GitRepository{}}, nil
}

func (s *dispatcherStub) GetGitStatus(ctx context.Context, request engine.GetGitStatusRequest) (engine.GitStatus, error) {
	if s.gitStatusFn != nil {
		return s.gitStatusFn(ctx, request)
	}
	return engine.GitStatus{Files: []engine.GitFileStatus{}}, nil
}

func (s *dispatcherStub) GetGitDiff(ctx context.Context, request engine.GetGitDiffRequest) (engine.GitDiff, error) {
	if s.gitDiffFn != nil {
		return s.gitDiffFn(ctx, request)
	}
	return engine.GitDiff{}, nil
}

func (s *dispatcherStub) StageGitPaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	if s.gitStageFn != nil {
		return s.gitStageFn(ctx, request)
	}
	return engine.GitMutationResult{}, nil
}

func (s *dispatcherStub) UnstageGitPaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	if s.gitUnstageFn != nil {
		return s.gitUnstageFn(ctx, request)
	}
	return engine.GitMutationResult{}, nil
}

func (s *dispatcherStub) DiscardGitChanges(ctx context.Context, request engine.DiscardGitChangesRequest) (engine.GitMutationResult, error) {
	if s.gitDiscardFn != nil {
		return s.gitDiscardFn(ctx, request)
	}
	return engine.GitMutationResult{}, nil
}

func (s *dispatcherStub) CommitGitChanges(ctx context.Context, request engine.CommitGitChangesRequest) (engine.GitCommitResult, error) {
	if s.gitCommitFn != nil {
		return s.gitCommitFn(ctx, request)
	}
	return engine.GitCommitResult{}, nil
}

func (s *dispatcherStub) ResetSoftGitCommit(ctx context.Context, request engine.ResetSoftGitCommitRequest) (engine.GitMutationResult, error) {
	if s.gitResetSoftFn != nil {
		return s.gitResetSoftFn(ctx, request)
	}
	return engine.GitMutationResult{}, nil
}

func (s *dispatcherStub) SubscribeOperationEvents(ctx context.Context, r engine.SubscribeOperationEventsRequest) (<-chan engine.Event, error) {
	if s.subscribeFn != nil {
		return s.subscribeFn(ctx, r)
	}
	ch := make(chan engine.Event)
	return ch, nil
}

func dispatcherRequest(method, params string) protocol.Request {
	return protocol.Request{
		Protocol: protocol.Name,
		Version:  protocol.CurrentVersion,
		Type:     protocol.MessageRequest,
		ID:       "request-1",
		Method:   method,
		Params:   json.RawMessage(params),
	}
}

func TestControlDispatcherDispatchesTypedRPCsAndSanitizesOperations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sessionID := "0123456789abcdef01234567"
	operationID := "op_0123456789abcdef"
	operation := engine.Operation{
		ID:          operationID,
		SessionID:   sessionID,
		Kind:        engine.OperationKindPrompt,
		State:       engine.OperationStateRunning,
		EventCursor: 7,
		Failure:     engine.NewServiceError(engine.CodeUnavailable, "provider unavailable", true, io.ErrUnexpectedEOF),
	}
	var submitted engine.SubmitOperationRequest
	var listedOperations engine.ListOperationsRequest
	var previewRequest engine.PreviewTerminalOutputRequest
	var approval engine.ApprovalResponse
	var selectedModel engine.SelectModelRequest
	var requestedUsageFilter engine.UsageReportFilter
	var listedCheckpoints engine.ListSessionCheckpointsRequest
	var restoredCheckpoint engine.RestoreSessionCheckpointRequest
	var acknowledgedCheckpoint engine.AcknowledgeSessionCheckpointReviewRequest
	var gitStatusRequest engine.GetGitStatusRequest
	var gitDiffRequest engine.GetGitDiffRequest
	var gitStageRequest engine.MutateGitPathsRequest
	var gitUnstageRequest engine.MutateGitPathsRequest
	var gitDiscardRequest engine.DiscardGitChangesRequest
	var gitCommitRequest engine.CommitGitChangesRequest
	var gitResetSoftRequest engine.ResetSoftGitCommitRequest
	usageReport := engine.UsageReport{
		Requests:               4,
		UnknownPricingRequests: 1,
	}
	usageExport := engine.UsageCSVExport{
		Filename:    "coder-usage-20261208-120000.csv",
		ContentType: "text/csv; charset=utf-8",
		Content:     "created_at,provider,model\n",
		RecordCount: 0,
	}
	modelSnapshot := engine.ModelSnapshot{
		Provider: "lm_studio",
		Model:    "qwen-local",
		BaseURL:  "http://localhost:1234/v1",
		Providers: []engine.ProviderModelOption{{
			Provider:           "openai_compatible",
			Status:             engine.ProviderModelStatusUnsupported,
			DiscoverySupported: false,
		}},
	}
	stub := &dispatcherStub{
		modelSnapshotFn: func(context.Context) (engine.ModelSnapshot, error) {
			return modelSnapshot, nil
		},
		selectModelFn: func(_ context.Context, request engine.SelectModelRequest) (engine.ModelSnapshot, error) {
			selectedModel = request
			return modelSnapshot, nil
		},
		usageReportFn: func(_ context.Context, filter engine.UsageReportFilter) (engine.UsageReport, error) {
			requestedUsageFilter = filter
			return usageReport, nil
		},
		usageExportFn: func(_ context.Context, filter engine.UsageReportFilter) (engine.UsageCSVExport, error) {
			requestedUsageFilter = filter
			return usageExport, nil
		},
		gitRepositoriesFn: func(context.Context, engine.ListGitRepositoriesRequest) (engine.ListGitRepositoriesResult, error) {
			return engine.ListGitRepositoriesResult{Repositories: []engine.GitRepository{{Path: ".", Name: "coder"}}}, nil
		},
		gitStatusFn: func(_ context.Context, request engine.GetGitStatusRequest) (engine.GitStatus, error) {
			gitStatusRequest = request
			return engine.GitStatus{RepositoryPath: request.RepositoryPath, Branch: "main", Clean: true, Files: []engine.GitFileStatus{}}, nil
		},
		gitDiffFn: func(_ context.Context, request engine.GetGitDiffRequest) (engine.GitDiff, error) {
			gitDiffRequest = request
			return engine.GitDiff{RepositoryPath: request.RepositoryPath, Path: request.Path, Content: "diff --git a/file b/file", Bytes: 24}, nil
		},
		gitStageFn: func(_ context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
			gitStageRequest = request
			return engine.GitMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		gitUnstageFn: func(_ context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
			gitUnstageRequest = request
			return engine.GitMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		gitDiscardFn: func(_ context.Context, request engine.DiscardGitChangesRequest) (engine.GitMutationResult, error) {
			gitDiscardRequest = request
			return engine.GitMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		gitCommitFn: func(_ context.Context, request engine.CommitGitChangesRequest) (engine.GitCommitResult, error) {
			gitCommitRequest = request
			return engine.GitCommitResult{RepositoryPath: request.RepositoryPath, CommitSHA: "abc123"}, nil
		},
		gitResetSoftFn: func(_ context.Context, request engine.ResetSoftGitCommitRequest) (engine.GitMutationResult, error) {
			gitResetSoftRequest = request
			return engine.GitMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		listFn: func(context.Context) ([]engine.Session, error) {
			return []engine.Session{{ID: sessionID, Workspace: "/workspace"}}, nil
		},
		listOperationsFn: func(_ context.Context, request engine.ListOperationsRequest) (engine.ListOperationsResult, error) {
			listedOperations = request
			return engine.ListOperationsResult{Operations: []engine.Operation{operation}, Truncated: true}, nil
		},
		previewTerminalOutputFn: func(_ context.Context, request engine.PreviewTerminalOutputRequest) (engine.PreviewTerminalOutputResult, error) {
			previewRequest = request
			return engine.PreviewTerminalOutputResult{Preview: "[REDACTED]", OriginalBytes: len(request.Text)}, nil
		},
		checkpointsFn: func(_ context.Context, request engine.ListSessionCheckpointsRequest) (engine.ListSessionCheckpointsResult, error) {
			listedCheckpoints = request
			return engine.ListSessionCheckpointsResult{
				SessionID: sessionID,
				Checkpoints: []engine.SessionCheckpoint{{
					ID: "abcdef0123456789abcdef01", SessionID: sessionID, OperationID: operationID,
				}},
			}, nil
		},
		restoreCheckpointFn: func(_ context.Context, request engine.RestoreSessionCheckpointRequest) (engine.RestoreSessionCheckpointResult, error) {
			restoredCheckpoint = request
			return engine.RestoreSessionCheckpointResult{
				Session:    engine.Session{ID: sessionID},
				Checkpoint: engine.SessionCheckpoint{ID: request.CheckpointID},
				Recovery:   engine.SessionRecovery{State: engine.RecoveryStateRecovered, RequiresReview: true},
			}, nil
		},
		ackCheckpointReviewFn: func(_ context.Context, request engine.AcknowledgeSessionCheckpointReviewRequest) (engine.SessionRecovery, error) {
			acknowledgedCheckpoint = request
			return engine.SessionRecovery{State: engine.RecoveryStateRecovered, RequiresReview: false}, nil
		},
		createFn: func(_ context.Context, request engine.CreateSessionRequest) (engine.Session, error) {
			if request.Model != "provider/model" {
				t.Fatalf("model = %q", request.Model)
			}
			return engine.Session{ID: sessionID}, nil
		},
		submitFn: func(_ context.Context, request engine.SubmitOperationRequest) (engine.Operation, error) {
			submitted = request
			return operation, nil
		},
		respondFn: func(_ context.Context, request engine.ApprovalResponse) error {
			approval = request
			return nil
		},
	}
	d := newControlDispatcher(ctx, cancel, stub, &controlProtocolWriter{output: io.Discard})

	for _, tc := range []struct{ method, params string }{
		{"health.get", "{}"},
		{"sessions.list", "{}"},
		{"sessions.checkpoints.list", "{\"session_id\":\"" + sessionID + "\"}"},
		{"sessions.checkpoints.restore", "{\"session_id\":\"" + sessionID + "\",\"checkpoint_id\":\"abcdef0123456789abcdef01\",\"expected_last_operation_id\":\"" + operationID + "\"}"},
		{"sessions.checkpoints.review.acknowledge", "{\"session_id\":\"" + sessionID + "\",\"checkpoint_id\":\"abcdef0123456789abcdef01\"}"},
		{"sessions.create", "{\"model\":\"provider/model\"}"},
		{"operations.submit", "{\"session_id\":\"" + sessionID + "\",\"idempotency_key\":\"desktop-1\",\"prompt\":\"hello\",\"retry_of_operation_id\":\"op_previous\"}"},
		{"operations.list", "{\"session_id\":\"" + sessionID + "\",\"limit\":10}"},
		{"terminal.output.preview", "{\"text\":\"password=visible\"}"},
		{"approvals.respond", "{\"approval_id\":\"approval-1\",\"operation_id\":\"" + operationID + "\",\"decision\":\"approve\"}"},
		{"models.get", "{}"},
		{"models.select", "{\"provider\":\"lm_studio\",\"base_url\":\"http://localhost:1234/v1\",\"model\":\"qwen-local\"}"},
		{"usage.report.get", "{\"provider\":\"openai\",\"model\":\"gpt-test\"}"},
		{"usage.export.csv", "{\"provider\":\"openai\",\"model\":\"gpt-test\"}"},
		{"git.repositories.list", "{}"},
		{"git.status.get", "{\"repository_path\":\"packages/api\"}"},
		{"git.diff.get", "{\"repository_path\":\"packages/api\",\"path\":\"src/main.go\",\"staged\":true,\"context_lines\":5}"},
		{"git.stage", "{\"repository_path\":\"packages/api\",\"paths\":[\"src/main.go\"],\"expected_status_snapshot_id\":\"status-snapshot\",\"expected_index_snapshot_id\":\"index-snapshot\"}"},
		{"git.unstage", "{\"repository_path\":\"packages/api\",\"paths\":[\"src/main.go\"],\"expected_status_snapshot_id\":\"status-snapshot\",\"expected_index_snapshot_id\":\"index-snapshot\"}"},
		{"git.discard", "{\"repository_path\":\"packages/api\",\"path\":\"src/main.go\",\"expected_diff_snapshot_id\":\"diff-snapshot\"}"},
		{"git.commit", "{\"repository_path\":\"packages/api\",\"message\":\"fix: update api\",\"expected_index_snapshot_id\":\"index-snapshot\"}"},
		{"git.reset.soft", "{\"repository_path\":\"packages/api\",\"expected_head_commit_sha\":\"head-sha\",\"expected_status_snapshot_id\":\"status-snapshot\",\"expected_index_snapshot_id\":\"index-snapshot\"}"},
	} {
		result, failure := d.dispatch(dispatcherRequest(tc.method, tc.params))
		if failure != nil {
			t.Fatalf("%s failure: %#v", tc.method, failure)
		}
		if tc.method == "terminal.output.preview" {
			if previewRequest.Text != "password=visible" {
				t.Fatalf("preview request = %#v", previewRequest)
			}
			raw, err := json.Marshal(result.value)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["preview"] != "[REDACTED]" {
				t.Fatalf("preview result = %#v", payload)
			}
		}
		if tc.method == "usage.report.get" {
			raw, err := json.Marshal(result.value)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["requests"] != float64(4) || payload["unknown_pricing_requests"] != float64(1) {
				t.Fatalf("usage report DTO = %#v", payload)
			}
		}
		if tc.method == "usage.export.csv" {
			raw, err := json.Marshal(result.value)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["filename"] != usageExport.Filename || payload["content_type"] != usageExport.ContentType ||
				payload["content"] != usageExport.Content {
				t.Fatalf("CSV export DTO = %#v", payload)
			}
			if _, hasPath := payload["path"]; hasPath {
				t.Fatalf("CSV export DTO must not expose a path: %#v", payload)
			}
		}
		if tc.method == "operations.list" {
			raw, err := json.Marshal(result.value)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			operations, ok := payload["operations"].([]any)
			if !ok || len(operations) != 1 || payload["truncated"] != true {
				t.Fatalf("operations list DTO = %#v", payload)
			}
			listed, ok := operations[0].(map[string]any)
			if !ok || listed["id"] != operationID || listed["session_id"] != sessionID {
				t.Fatalf("listed operation DTO = %#v", operations[0])
			}
		}
		if tc.method == "operations.submit" {
			raw, err := json.Marshal(result.value)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal(raw, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["id"] != operationID || payload["session_id"] != sessionID || payload["event_cursor"] != float64(7) {
				t.Fatalf("operation DTO = %#v", payload)
			}
			failureDTO, ok := payload["failure"].(map[string]any)
			if !ok || failureDTO["code"] != "unavailable" {
				t.Fatalf("failure DTO = %#v", payload["failure"])
			}
			if string(raw) == "" || containsBytes(raw, []byte("unexpected EOF")) || containsBytes(raw, []byte("Cause")) {
				t.Fatalf("wire DTO leaked local error details: %s", raw)
			}
		}
	}
	if listedOperations.SessionID != sessionID || listedOperations.Limit != 10 {
		t.Fatalf("list operations request = %#v", listedOperations)
	}
	if submitted.SessionID != sessionID || submitted.IdempotencyKey != "desktop-1" ||
		submitted.Prompt != "hello" || submitted.RetryOfOperationID != "op_previous" {
		t.Fatalf("submit request = %#v", submitted)
	}
	if approval.ApprovalID != "approval-1" || approval.OperationID != operationID || approval.Decision != engine.ApprovalDecisionApprove {
		t.Fatalf("approval request = %#v", approval)
	}
	if selectedModel.Provider != "lm_studio" || selectedModel.BaseURL != "http://localhost:1234/v1" || selectedModel.Model != "qwen-local" {
		t.Fatalf("model selection request = %#v", selectedModel)
	}
	if requestedUsageFilter.Provider != "openai" || requestedUsageFilter.Model != "gpt-test" {
		t.Fatalf("usage filter = %#v", requestedUsageFilter)
	}
	if gitStatusRequest.RepositoryPath != "packages/api" {
		t.Fatalf("Git status request = %#v", gitStatusRequest)
	}
	if gitDiffRequest.RepositoryPath != "packages/api" || gitDiffRequest.Path != "src/main.go" ||
		!gitDiffRequest.Staged || gitDiffRequest.ContextLines != 5 {
		t.Fatalf("Git diff request = %#v", gitDiffRequest)
	}
	if gitStageRequest.RepositoryPath != "packages/api" || len(gitStageRequest.Paths) != 1 ||
		gitStageRequest.Paths[0] != "src/main.go" || gitStageRequest.ExpectedStatusSnapshotID != "status-snapshot" ||
		gitStageRequest.ExpectedIndexSnapshotID != "index-snapshot" {
		t.Fatalf("Git stage request = %#v", gitStageRequest)
	}
	if gitUnstageRequest.RepositoryPath != "packages/api" || len(gitUnstageRequest.Paths) != 1 ||
		gitUnstageRequest.Paths[0] != "src/main.go" || gitUnstageRequest.ExpectedStatusSnapshotID != "status-snapshot" ||
		gitUnstageRequest.ExpectedIndexSnapshotID != "index-snapshot" {
		t.Fatalf("Git unstage request = %#v", gitUnstageRequest)
	}
	if gitDiscardRequest.RepositoryPath != "packages/api" || gitDiscardRequest.Path != "src/main.go" ||
		gitDiscardRequest.ExpectedDiffSnapshotID != "diff-snapshot" {
		t.Fatalf("Git discard request = %#v", gitDiscardRequest)
	}
	if gitCommitRequest.RepositoryPath != "packages/api" || gitCommitRequest.Message != "fix: update api" ||
		gitCommitRequest.ExpectedIndexSnapshotID != "index-snapshot" {
		t.Fatalf("Git commit request = %#v", gitCommitRequest)
	}
	if gitResetSoftRequest.RepositoryPath != "packages/api" ||
		gitResetSoftRequest.ExpectedHeadCommitSHA != "head-sha" ||
		gitResetSoftRequest.ExpectedStatusSnapshotID != "status-snapshot" ||
		gitResetSoftRequest.ExpectedIndexSnapshotID != "index-snapshot" {
		t.Fatalf("Git soft reset request = %#v", gitResetSoftRequest)
	}

	if listedCheckpoints.SessionID != sessionID {
		t.Fatalf("checkpoint list request = %#v", listedCheckpoints)
	}
	if restoredCheckpoint.SessionID != sessionID ||
		restoredCheckpoint.CheckpointID != "abcdef0123456789abcdef01" ||
		restoredCheckpoint.ExpectedLastOperationID != operationID {
		t.Fatalf("checkpoint restore request = %#v", restoredCheckpoint)
	}
	if acknowledgedCheckpoint.SessionID != sessionID ||
		acknowledgedCheckpoint.CheckpointID != "abcdef0123456789abcdef01" {
		t.Fatalf("checkpoint review request = %#v", acknowledgedCheckpoint)
	}

	_, failure := d.dispatch(dispatcherRequest("sessions.create", "{\"model\":\"m\",\"unexpected\":true}"))
	if failure == nil || failure.code != "invalid_argument" {
		t.Fatalf("unknown-field failure = %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("models.select", "{\"provider\":\"openai\",\"unexpected\":true}"))
	if failure == nil || failure.code != "invalid_argument" {
		t.Fatalf("unknown model-selection field failure = %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("usage.report.get", "{\"unexpected\":true}"))
	if failure == nil || failure.code != "invalid_argument" {
		t.Fatalf("unknown usage filter field failure = %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("git.status.get", "{\"repository_path\":\".\",\"unexpected\":true}"))
	if failure == nil || failure.code != "invalid_argument" {
		t.Fatalf("unknown Git status field failure = %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("git.stage", "{\"repository_path\":\".\",\"paths\":[\"file.txt\"],\"expected_status_snapshot_id\":\"s\",\"unexpected\":true}"))
	if failure == nil || failure.code != "invalid_argument" {
		t.Fatalf("unknown Git stage field failure = %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("git.diff.get", "{\"repository_path\":\".\",\"context_lines\":99}"))
	if failure != nil {
		t.Fatalf("Git diff parameter validation belongs to the service; decode should succeed: %#v", failure)
	}
	_, failure = d.dispatch(dispatcherRequest("future.method", "{}"))
	if failure == nil || failure.code != "method_not_found" {
		t.Fatalf("unknown-method failure = %#v", failure)
	}
}

func containsBytes(value, part []byte) bool {
	for i := 0; i+len(part) <= len(value); i++ {
		match := true
		for j := range part {
			if value[i+j] != part[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func TestControlDispatcherMultiplexesCorrelatedResponses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stub := &dispatcherStub{
		listFn: func(context.Context) ([]engine.Session, error) {
			time.Sleep(80 * time.Millisecond)
			return []engine.Session{}, nil
		},
		createFn: func(context.Context, engine.CreateSessionRequest) (engine.Session, error) {
			return engine.Session{ID: "fast-session"}, nil
		},
	}
	clientReader, serverWriter := io.Pipe()
	serverReader, clientWriter := io.Pipe()
	d := newControlDispatcher(ctx, cancel, stub, &controlProtocolWriter{output: serverWriter})
	incoming := make(chan controlInbound, 4)
	done := make(chan error, 1)
	go func() { done <- d.serve(incoming) }()
	decoder := protocol.NewDecoder(clientReader)

	incoming <- controlInbound{message: dispatcherRequest("sessions.list", "{}")}
	fast := dispatcherRequest("sessions.create", "{}")
	fast.ID = "fast"
	incoming <- controlInbound{message: fast}

	first, err := decoder.Read()
	if err != nil {
		t.Fatalf("read first response: %v", err)
	}
	firstResponse, ok := first.(protocol.Response)
	if !ok || firstResponse.ID != "fast" {
		t.Fatalf("first response = %#v", first)
	}
	second, err := decoder.Read()
	if err != nil {
		t.Fatalf("read second response: %v", err)
	}
	secondResponse, ok := second.(protocol.Response)
	if !ok || secondResponse.ID != "request-1" {
		t.Fatalf("second response = %#v", second)
	}

	shutdown := dispatcherRequest(controlCapabilityShutdown, "{}")
	shutdown.ID = "shutdown"
	incoming <- controlInbound{message: shutdown}
	ack, err := decoder.Read()
	if err != nil {
		t.Fatalf("read shutdown response: %v", err)
	}
	if response, ok := ack.(protocol.Response); !ok || response.ID != "shutdown" {
		t.Fatalf("shutdown response = %#v", ack)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dispatcher did not shut down")
	}
	_ = clientWriter.Close()
	_ = clientReader.Close()
	_ = serverReader.Close()
	_ = serverWriter.Close()
}

func TestControlDispatcherUnsubscribeCancelsEngineSubscription(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serviceContext := make(chan context.Context, 1)
	stub := &dispatcherStub{
		subscribeFn: func(ctx context.Context, _ engine.SubscribeOperationEventsRequest) (<-chan engine.Event, error) {
			serviceContext <- ctx
			return make(chan engine.Event), nil
		},
	}
	d := newControlDispatcher(ctx, cancel, stub, &controlProtocolWriter{output: io.Discard})
	result, failure := d.dispatch(dispatcherRequest("operations.events.subscribe", "{\"operation_id\":\"op_0123456789abcdef\"}"))
	if failure != nil {
		t.Fatalf("subscribe failure: %#v", failure)
	}
	result.afterResponse(true)
	engineCtx := <-serviceContext

	subscriptionID := result.value.(map[string]any)["subscription_id"].(string)
	unsubscribe, failure := d.dispatch(dispatcherRequest(
		"operations.events.unsubscribe",
		"{\"subscription_id\":\""+subscriptionID+"\"}",
	))
	if failure != nil {
		t.Fatalf("unsubscribe failure: %#v", failure)
	}
	unsubscribe.afterResponse(true)

	select {
	case <-engineCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("unsubscribe did not cancel the engine subscription context")
	}
	d.workers.Wait()
}

func TestWireOperationIncludesOnlySafeRecoveryFrontierMetadata(t *testing.T) {
	operation := engine.Operation{
		ID: "op-safe",
		Reconciliation: &engine.OperationReconciliation{
			State: engine.RecoveryStateRecovered,
			Frontier: &engine.RecoveryFrontier{
				JournalCursor: 55, SessionState: "idle", RunID: "run-55",
				PendingInputCount: 3, CheckpointSelectionSupported: false,
				CheckpointSelectionReason: "append-only journal",
			},
		},
	}
	encoded, err := json.Marshal(toWireOperation(operation))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	reconciliation, ok := decoded["reconciliation"].(map[string]any)
	if !ok {
		t.Fatalf("wire operation has no reconciliation: %s", encoded)
	}
	frontier, ok := reconciliation["frontier"].(map[string]any)
	if !ok || frontier["journal_cursor"] != float64(55) || frontier["checkpoint_selection_supported"] != false {
		t.Fatalf("wire frontier = %#v", frontier)
	}
	for _, forbidden := range []string{"payload", "messages", "arguments"} {
		if _, exists := frontier[forbidden]; exists {
			t.Fatalf("wire frontier contains forbidden %q: %#v", forbidden, frontier)
		}
	}
}
