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
