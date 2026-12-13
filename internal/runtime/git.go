package runtime

import (
	"context"

	"github.com/ubpat16/coder/internal/engine"
)

func (s *engineService) ListGitRepositories(ctx context.Context, request engine.ListGitRepositoriesRequest) (engine.ListGitRepositoriesResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ListGitRepositoriesResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.ListGitRepositoriesResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.ListRepositories(ctx, request)
}

func (s *engineService) GetGitStatus(ctx context.Context, request engine.GetGitStatusRequest) (engine.GitStatus, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitStatus{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitStatus{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.GetStatus(ctx, request)
}

func (s *engineService) GetGitDiff(ctx context.Context, request engine.GetGitDiffRequest) (engine.GitDiff, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitDiff{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitDiff{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.GetDiff(ctx, request)
}


func (s *engineService) StageGitPaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.StagePaths(ctx, request)
}

func (s *engineService) UnstageGitPaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.UnstagePaths(ctx, request)
}

func (s *engineService) DiscardGitChanges(ctx context.Context, request engine.DiscardGitChangesRequest) (engine.GitMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.DiscardChanges(ctx, request)
}

func (s *engineService) CommitGitChanges(ctx context.Context, request engine.CommitGitChangesRequest) (engine.GitCommitResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitCommitResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.CommitChanges(ctx, request)
}

func (s *engineService) ResetSoftGitCommit(ctx context.Context, request engine.ResetSoftGitCommitRequest) (engine.GitMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.ResetLastCommitSoft(ctx, request)
}


func (s *engineService) ListGitBranches(ctx context.Context, request engine.ListGitBranchesRequest) (engine.ListGitBranchesResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ListGitBranchesResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.ListGitBranchesResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.ListBranches(ctx, request)
}

func (s *engineService) CreateGitBranch(ctx context.Context, request engine.CreateGitBranchRequest) (engine.GitBranchMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.CreateBranch(ctx, request)
}

func (s *engineService) SwitchGitBranch(ctx context.Context, request engine.SwitchGitBranchRequest) (engine.GitBranchMutationResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.SwitchBranch(ctx, request)
}

func (s *engineService) ListGitHistory(ctx context.Context, request engine.ListGitHistoryRequest) (engine.ListGitHistoryResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ListGitHistoryResult{}, err
	}
	if s.runtime == nil || s.runtime.GitService == nil {
		return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeUnavailable, "Git service is unavailable", true, nil)
	}
	return s.runtime.GitService.ListHistory(ctx, request)
}
