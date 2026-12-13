package headless

import (
	"context"
	"io"
	"testing"

	"github.com/ubpat16/coder/internal/engine"
)

type gitWorkflowDispatcherStub struct {
	engine.EngineService
	branchesFn func(context.Context, engine.ListGitBranchesRequest) (engine.ListGitBranchesResult, error)
	createFn   func(context.Context, engine.CreateGitBranchRequest) (engine.GitBranchMutationResult, error)
	switchFn   func(context.Context, engine.SwitchGitBranchRequest) (engine.GitBranchMutationResult, error)
	historyFn  func(context.Context, engine.ListGitHistoryRequest) (engine.ListGitHistoryResult, error)
}

func (s *gitWorkflowDispatcherStub) ListGitBranches(ctx context.Context, request engine.ListGitBranchesRequest) (engine.ListGitBranchesResult, error) {
	return s.branchesFn(ctx, request)
}
func (s *gitWorkflowDispatcherStub) CreateGitBranch(ctx context.Context, request engine.CreateGitBranchRequest) (engine.GitBranchMutationResult, error) {
	return s.createFn(ctx, request)
}
func (s *gitWorkflowDispatcherStub) SwitchGitBranch(ctx context.Context, request engine.SwitchGitBranchRequest) (engine.GitBranchMutationResult, error) {
	return s.switchFn(ctx, request)
}
func (s *gitWorkflowDispatcherStub) ListGitHistory(ctx context.Context, request engine.ListGitHistoryRequest) (engine.ListGitHistoryResult, error) {
	return s.historyFn(ctx, request)
}

func TestControlDispatcherDispatchesGitBranchAndHistoryRPCs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var listed engine.ListGitBranchesRequest
	var created engine.CreateGitBranchRequest
	var switched engine.SwitchGitBranchRequest
	var history engine.ListGitHistoryRequest
	stub := &gitWorkflowDispatcherStub{
		branchesFn: func(_ context.Context, request engine.ListGitBranchesRequest) (engine.ListGitBranchesResult, error) {
			listed = request
			return engine.ListGitBranchesResult{
				RepositoryPath: request.RepositoryPath,
				LocalBranches:  []engine.GitBranch{{Name: "main", Current: true}},
				RemoteBranches: []engine.GitBranch{{Name: "origin/main", Remote: true}},
			}, nil
		},
		createFn: func(_ context.Context, request engine.CreateGitBranchRequest) (engine.GitBranchMutationResult, error) {
			created = request
			return engine.GitBranchMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		switchFn: func(_ context.Context, request engine.SwitchGitBranchRequest) (engine.GitBranchMutationResult, error) {
			switched = request
			return engine.GitBranchMutationResult{RepositoryPath: request.RepositoryPath}, nil
		},
		historyFn: func(_ context.Context, request engine.ListGitHistoryRequest) (engine.ListGitHistoryResult, error) {
			history = request
			return engine.ListGitHistoryResult{
				RepositoryPath: request.RepositoryPath,
				Commits:        []engine.GitCommitSummary{{SHA: "0123456789012345678901234567890123456789", ShortSHA: "0123456", Subject: "history"}},
			}, nil
		},
	}
	dispatcher := newControlDispatcher(ctx, cancel, stub, &controlProtocolWriter{output: io.Discard})

	cases := []struct{ method, params string }{
		{"git.branches.list", `{"repository_path":"packages/api"}`},
		{"git.branch.create", `{"repository_path":"packages/api","branch_name":"feature/demo","expected_head_commit_sha":"head-sha"}`},
		{"git.branch.switch", `{"repository_path":"packages/api","branch_name":"main","expected_head_commit_sha":"head-sha","expected_status_snapshot_id":"status-id","expected_index_snapshot_id":"index-id","confirm_dirty":true}`},
		{"git.history.list", `{"repository_path":"packages/api","limit":10,"cursor":"cursor-id"}`},
	}
	for _, test := range cases {
		result, failure := dispatcher.dispatch(dispatcherRequest(test.method, test.params))
		if failure != nil {
			t.Fatalf("%s failure = %#v", test.method, failure)
		}
		if result.value == nil {
			t.Fatalf("%s returned a nil result", test.method)
		}
	}
	if listed.RepositoryPath != "packages/api" {
		t.Fatalf("branch list request = %#v", listed)
	}
	if created.RepositoryPath != "packages/api" || created.BranchName != "feature/demo" || created.ExpectedHeadCommitSHA != "head-sha" {
		t.Fatalf("branch create request = %#v", created)
	}
	if switched.RepositoryPath != "packages/api" || switched.BranchName != "main" ||
		switched.ExpectedHeadCommitSHA != "head-sha" || switched.ExpectedStatusSnapshotID != "status-id" ||
		switched.ExpectedIndexSnapshotID != "index-id" || !switched.ConfirmDirty {
		t.Fatalf("branch switch request = %#v", switched)
	}
	if history.RepositoryPath != "packages/api" || history.Limit != 10 || history.Cursor != "cursor-id" {
		t.Fatalf("history request = %#v", history)
	}

	for _, test := range []struct{ method, params string }{
		{"git.branches.list", `{"repository_path":".","unexpected":true}`},
		{"git.branch.create", `{"repository_path":".","branch_name":"new","expected_head_commit_sha":"sha","unexpected":true}`},
		{"git.branch.switch", `{"repository_path":".","branch_name":"main","expected_head_commit_sha":"sha","expected_status_snapshot_id":"s","expected_index_snapshot_id":"i","unexpected":true}`},
		{"git.history.list", `{"repository_path":".","limit":10,"unexpected":true}`},
	} {
		_, failure := dispatcher.dispatch(dispatcherRequest(test.method, test.params))
		if failure == nil || failure.code != "invalid_argument" {
			t.Fatalf("%s unknown-field failure = %#v", test.method, failure)
		}
	}
}
