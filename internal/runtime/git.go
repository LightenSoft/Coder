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
