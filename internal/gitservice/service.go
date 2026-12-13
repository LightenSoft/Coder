// Package gitservice provides one workspace-scoped Git boundary shared by
// Coder Agent and host RPC adapters.
package gitservice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/workspace"
)

const (
	maxRepositoryCount       = 128
	maxRepositoryWalkDirs    = 20000
	maxRepositoryWalkDepth   = 16
	maxStatusOutputBytes     = 2 << 20
	maxStatusFileEntries     = 2000
	maxDiffOutputBytes       = 1 << 20
	maxGitErrorBytes         = 8 << 10
	maxGitMutationPaths      = 100
	maxGitCommitMessageBytes = 64 << 10
	maxDiscardSnapshotBytes  = 32 << 20
)

var skippedDirectories = map[string]struct{}{
	".git": {}, "node_modules": {}, "vendor": {}, ".venv": {},
	"venv": {}, "dist": {}, "build": {}, "target": {},
}

// Service executes a fixed Git executable with structured arguments. The
// workspace is canonicalized by internal/workspace before it reaches here.
type Service struct {
	workspace *workspace.Workspace
	gitBinary string

	lockMu sync.Mutex
	locks  map[string]*sync.Mutex
}

// New creates a Git service without making Git availability a startup
// requirement. Read requests report CodeUnavailable when Git is not installed.
func New(w *workspace.Workspace) *Service {
	binary, _ := exec.LookPath("git")
	return &Service{
		workspace: w,
		gitBinary: binary,
		locks:     make(map[string]*sync.Mutex),
	}
}

// ListRepositories discovers repositories and worktrees without following
// directory symlinks or leaving the canonical workspace.
func (s *Service) ListRepositories(ctx context.Context, _ engine.ListGitRepositoriesRequest) (engine.ListGitRepositoriesResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.ListGitRepositoriesResult{}, err
	}
	root := s.workspace.Root
	result := engine.ListGitRepositoriesResult{
		Repositories: make([]engine.GitRepository, 0),
	}
	directories := 0
	seen := make(map[string]struct{})

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			result.Truncated = true
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		directories++
		if directories > maxRepositoryWalkDirs {
			result.Truncated = true
			return fs.SkipAll
		}
		relative, relErr := filepath.Rel(root, path)
		if relErr != nil {
			result.Truncated = true
			return nil
		}
		depth := 0
		if relative != "." {
			depth = strings.Count(relative, string(filepath.Separator)) + 1
		}
		if depth > maxRepositoryWalkDepth {
			result.Truncated = true
			return fs.SkipDir
		}
		if path != root {
			if _, skip := skippedDirectories[entry.Name()]; skip {
				return fs.SkipDir
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				return nil
			}
		}

		marker := filepath.Join(path, ".git")
		markerInfo, markerErr := os.Lstat(marker)
		if markerErr != nil || (!markerInfo.IsDir() && !markerInfo.Mode().IsRegular()) {
			return nil
		}

		canonical, repositoryPath, err := s.discoverRepository(ctx, path)
		if err != nil {
			if code, ok := engine.ErrorCodeOf(err); ok && code == engine.CodePermissionDenied && len(result.Warnings) < 32 {
				relative, relErr := filepath.Rel(root, path)
				if relErr == nil {
					result.Warnings = append(result.Warnings, filepath.ToSlash(relative)+": Git does not trust or cannot access this repository")
				}
			}
			// A stale or invalid .git marker should not make the whole workspace
			// unavailable. Permission warnings remain visible in the snapshot.
			return nil
		}
		if _, exists := seen[canonical]; exists {
			return nil
		}
		seen[canonical] = struct{}{}
		if len(result.Repositories) >= maxRepositoryCount {
			result.Truncated = true
			return fs.SkipAll
		}
		name := filepath.Base(canonical)
		if canonical == root {
			name = filepath.Base(root)
		}
		result.Repositories = append(result.Repositories, engine.GitRepository{
			Path:       repositoryPath,
			Name:       name,
			IsWorktree: s.isLinkedWorktree(ctx, path, markerInfo),
		})
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return engine.ListGitRepositoriesResult{}, engine.NewServiceError(
			engine.CodeUnavailable, "could not inspect workspace repositories", true, err,
		)
	}
	if err := contextServiceError(ctx); err != nil {
		return engine.ListGitRepositoriesResult{}, err
	}
	sort.Slice(result.Repositories, func(i, j int) bool {
		return result.Repositories[i].Path < result.Repositories[j].Path
	})
	return result, nil
}

// GetStatus returns branch metadata and the bounded porcelain-v2 working tree.
func (s *Service) GetStatus(ctx context.Context, request engine.GetGitStatusRequest) (engine.GitStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitStatus{}, err
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitStatus{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()
	return s.getStatusLocked(ctx, root, repositoryPath)
}

func (s *Service) getStatusLocked(ctx context.Context, root, repositoryPath string) (engine.GitStatus, error) {
	output, truncated, err := s.runGit(ctx, root, maxStatusOutputBytes,
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all",
	)
	if err != nil {
		return engine.GitStatus{}, err
	}
	status := parseStatus(output, truncated)
	status.RepositoryPath = repositoryPath
	if !truncated {
		status.StatusSnapshotID = hashSnapshotParts(root, string(output))
	}
	indexOutput, indexTruncated, indexErr := s.runGit(ctx, root, maxStatusOutputBytes,
		"ls-files", "--stage", "-z",
	)
	if indexErr == nil && !indexTruncated {
		status.IndexSnapshotID = hashSnapshotParts(root, string(indexOutput))
	}
	status.CommitIdentityConfigured = s.hasCommitIdentity(ctx, root)
	status.Operation = s.operationState(ctx, root)
	headSHA, headSubject, headHasParent, headErr := s.headCommitMetadata(ctx, root)
	if headErr != nil {
		return engine.GitStatus{}, headErr
	}
	status.HeadCommitSHA = headSHA
	status.HeadCommitSubject = headSubject
	status.HeadHasParent = headHasParent
	if err := contextServiceError(ctx); err != nil {
		return engine.GitStatus{}, err
	}
	return status, nil
}

// GetDiff returns a bounded staged or unstaged diff. External diff programs and
// text conversion filters are disabled; paths are always passed after "--".
func (s *Service) GetDiff(ctx context.Context, request engine.GetGitDiffRequest) (engine.GitDiff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitDiff{}, err
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitDiff{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()
	return s.getDiffLocked(ctx, root, repositoryPath, request)
}

func (s *Service) getDiffLocked(ctx context.Context, root, repositoryPath string, request engine.GetGitDiffRequest) (engine.GitDiff, error) {
	if request.ContextLines < 0 || request.ContextLines > 20 {
		return engine.GitDiff{}, engine.NewServiceError(engine.CodeInvalidArgument, "context_lines must be between 0 and 20", false, nil)
	}
	contextLines := request.ContextLines
	if contextLines == 0 {
		contextLines = 3
	}
	relativePath := ""
	if request.Path != "" {
		var err error
		relativePath, err = s.repositoryRelativePath(root, request.Path)
		if err != nil {
			return engine.GitDiff{}, err
		}
	}

	arguments := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color", fmt.Sprintf("--unified=%d", contextLines)}
	if request.Staged {
		arguments = append(arguments, "--cached")
	}
	if relativePath != "" {
		untracked := false
		if !request.Staged {
			statusOutput, _, statusErr := s.runGit(ctx, root, maxGitErrorBytes,
				"status", "--porcelain=v2", "-z", "--untracked-files=all", "--", ":(literal)"+relativePath,
			)
			if statusErr != nil {
				return engine.GitDiff{}, statusErr
			}
			untracked = bytes.HasPrefix(statusOutput, []byte("? "))
		}
		if untracked {
			arguments = []string{
				"diff", "--no-index", "--no-ext-diff", "--no-textconv", "--no-color",
				fmt.Sprintf("--unified=%d", contextLines), "--", os.DevNull, relativePath,
			}
		} else {
			arguments = append(arguments, "--", ":(literal)"+relativePath)
		}
	}

	output, totalBytes, truncated, snapshotID, err := s.runGitAllowExitStats(ctx, root, maxDiffOutputBytes, []int{1}, arguments...)
	if err != nil {
		return engine.GitDiff{}, err
	}
	// Bind every preview token to the canonical repository and exact path so
	// a snapshot from another repository cannot authorize this operation.
	snapshotID = hashSnapshotParts(root, relativePath, strconv.FormatBool(request.Staged), snapshotID)
	if !request.Staged && relativePath != "" {
		fileSnapshotID, snapshotErr := workingTreePathSnapshot(ctx, filepath.Join(root, filepath.FromSlash(relativePath)))
		if snapshotErr != nil {
			return engine.GitDiff{}, engine.NewServiceError(engine.CodeFailedPrecondition, "working-tree file changed or could not be fingerprinted safely", true, snapshotErr)
		}
		// Large or special files remain previewable, but they do not receive a
		// discard token because a complete content fingerprint would be costly
		// or ambiguous. The UI must keep discard disabled without this token.
		if fileSnapshotID == "" {
			snapshotID = ""
		} else {
			snapshotID = combineSnapshotIDs(snapshotID, fileSnapshotID)
		}
	}
	content := string(output)
	binary := strings.Contains(content, "Binary files ") || strings.Contains(content, "GIT binary patch")
	return engine.GitDiff{
		RepositoryPath: repositoryPath,
		Path:           relativePath,
		Staged:         request.Staged,
		Content:        strings.ToValidUTF8(content, "�"),
		Bytes:          totalBytes,
		Truncated:      truncated,
		Binary:         binary,
		SnapshotID:     snapshotID,
	}, nil
}

// StagePaths stages exact selected paths from the current status snapshot.
func (s *Service) StagePaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	return s.mutatePaths(ctx, request, true)
}

// UnstagePaths removes exact selected paths from the index while preserving
// their working-tree contents.
func (s *Service) UnstagePaths(ctx context.Context, request engine.MutateGitPathsRequest) (engine.GitMutationResult, error) {
	return s.mutatePaths(ctx, request, false)
}

func (s *Service) mutatePaths(ctx context.Context, request engine.MutateGitPathsRequest, stage bool) (engine.GitMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if len(request.Paths) == 0 || len(request.Paths) > maxGitMutationPaths {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument,
			fmt.Sprintf("paths must contain between 1 and %d entries", maxGitMutationPaths), false, nil)
	}
	if request.ExpectedStatusSnapshotID == "" || request.ExpectedIndexSnapshotID == "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "expected_status_snapshot_id and expected_index_snapshot_id are required", false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	if status.FilesTruncated || status.StatusSnapshotID == "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status is incomplete; refresh before changing files", true, nil)
	}
	if status.StatusSnapshotID != request.ExpectedStatusSnapshotID || status.IndexSnapshotID != request.ExpectedIndexSnapshotID {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status or index changed; refresh and retry the selected action", true, nil)
	}

	filesByPath := make(map[string]engine.GitFileStatus, len(status.Files))
	for _, file := range status.Files {
		filesByPath[file.Path] = file
	}
	pathspecs := make([]string, 0, len(request.Paths)*2)
	selected := make([]engine.GitFileStatus, 0, len(request.Paths))
	seenRequests := make(map[string]struct{}, len(request.Paths))
	seenPathspecs := make(map[string]struct{}, len(request.Paths)*2)
	appendPathspec := func(relative string) {
		if _, exists := seenPathspecs[relative]; exists {
			return
		}
		seenPathspecs[relative] = struct{}{}
		pathspecs = append(pathspecs, ":(literal)"+relative)
	}
	for _, requestedPath := range request.Paths {
		relative, pathErr := s.repositoryRelativePath(root, requestedPath)
		if pathErr != nil {
			return engine.GitMutationResult{}, pathErr
		}
		if relative != filepath.ToSlash(filepath.Clean(filepath.FromSlash(requestedPath))) {
			return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "each path must be a normalized repository-relative path", false, nil)
		}
		if _, duplicate := seenRequests[relative]; duplicate {
			return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "paths must not contain duplicates", false, nil)
		}
		seenRequests[relative] = struct{}{}
		file, exists := filesByPath[relative]
		if !exists {
			return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "a selected path is no longer changed; refresh repository status", true, nil)
		}
		if stage {
			if !file.Unstaged && !file.Untracked && !file.Conflicted {
				return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "a selected path has no working-tree changes to stage", false, nil)
			}
		} else {
			if file.Conflicted {
				return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "conflicted paths cannot be unstaged by this action", false, nil)
			}
			if !file.Staged {
				return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "a selected path has no staged changes to unstage", false, nil)
			}
		}
		selected = append(selected, file)
		// Porcelain-v2 represents a rename as one destination path plus its
		// original path. Mutating only the destination can leave half of a
		// rename staged, so include both exact paths in the Git pathspec.
		if file.OriginalPath != "" {
			original, originalErr := s.repositoryRelativePath(root, file.OriginalPath)
			if originalErr != nil {
				return engine.GitMutationResult{}, originalErr
			}
			if original != filepath.ToSlash(filepath.Clean(filepath.FromSlash(file.OriginalPath))) {
				return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "Git reported a non-normalized rename source path", false, nil)
			}
			appendPathspec(original)
		}
		appendPathspec(relative)
	}
	arguments := []string{"add", "--"}
	if !stage {
		hasHead, headErr := s.hasHead(ctx, root)
		if headErr != nil {
			return engine.GitMutationResult{}, headErr
		}
		if !hasHead {
			for _, file := range selected {
				if file.IndexStatus != "A" {
					return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "the initial commit contains an unsupported staged state; refresh and resolve it manually", false, nil)
				}
			}
			arguments = []string{"rm", "--cached", "--quiet", "--"}
		} else {
			arguments = []string{"restore", "--staged", "--"}
		}
	}
	arguments = append(arguments, pathspecs...)
	if _, _, err := s.runGit(ctx, root, maxGitErrorBytes, arguments...); err != nil {
		return engine.GitMutationResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	return engine.GitMutationResult{RepositoryPath: repositoryPath, Status: refreshed}, nil
}

func (s *Service) hasHead(ctx context.Context, root string) (bool, error) {
	output, _, err := s.runGitAllowExit(ctx, root, maxGitErrorBytes, []int{1},
		"rev-parse", "--verify", "--quiet", "HEAD",
	)
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(output)) > 0, nil
}

func (s *Service) headCommitMetadata(ctx context.Context, root string) (string, string, bool, error) {
	output, _, err := s.runGitAllowExit(ctx, root, maxGitErrorBytes, []int{1, 128},
		"rev-list", "--parents", "-n", "1", "HEAD",
	)
	if err != nil {
		return "", "", false, err
	}
	fields := strings.Fields(string(output))
	if len(fields) == 0 {
		return "", "", false, nil
	}
	subjectOutput, _, err := s.runGit(ctx, root, maxGitErrorBytes, "show", "-s", "--format=%s", "HEAD")
	if err != nil {
		return "", "", false, err
	}
	subject := strings.TrimSpace(string(subjectOutput))
	if len(subject) > 512 {
		subject = subject[:512]
	}
	return fields[0], subject, len(fields) > 1, nil
}

// DiscardChanges restores only the selected file's working-tree state. Staged
// changes are preserved, and untracked files are removed only after the exact
// working-tree diff snapshot has been checked again under the repository lock.
func (s *Service) DiscardChanges(ctx context.Context, request engine.DiscardGitChangesRequest) (engine.GitMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if request.ExpectedDiffSnapshotID == "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "expected_diff_snapshot_id is required", false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	relativePath, err := s.repositoryRelativePath(root, request.Path)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	if status.FilesTruncated {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status is incomplete; refresh before discarding changes", true, nil)
	}
	var selected *engine.GitFileStatus
	for index := range status.Files {
		if status.Files[index].Path == relativePath {
			selected = &status.Files[index]
			break
		}
	}
	if selected == nil || (!selected.Unstaged && !selected.Untracked) {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "the selected path no longer has working-tree changes; refresh before discarding", true, nil)
	}
	if selected.Conflicted {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "conflicted paths cannot be discarded by this action", false, nil)
	}
	currentDiff, err := s.getDiffLocked(ctx, root, repositoryPath, engine.GetGitDiffRequest{
		RepositoryPath: request.RepositoryPath,
		Path:           relativePath,
	})
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	if currentDiff.SnapshotID != request.ExpectedDiffSnapshotID {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "the file changed after the discard preview; refresh and review the diff again", true, nil)
	}

	arguments := []string{"restore", "--worktree", "--", ":(literal)" + relativePath}
	if selected.Untracked {
		arguments = []string{"clean", "-f", "--", ":(literal)" + relativePath}
	}
	if _, _, err := s.runGit(ctx, root, maxGitErrorBytes, arguments...); err != nil {
		return engine.GitMutationResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	return engine.GitMutationResult{RepositoryPath: repositoryPath, Status: refreshed}, nil
}

// CommitChanges commits exactly the validated index snapshot. Git hooks and
// configured signing remain enabled; failures are returned without retrying.
func (s *Service) CommitChanges(ctx context.Context, request engine.CommitGitChangesRequest) (engine.GitCommitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitCommitResult{}, err
	}
	message := strings.TrimSpace(request.Message)
	if message == "" || len(message) > maxGitCommitMessageBytes || strings.ContainsRune(request.Message, '\x00') {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeInvalidArgument,
			fmt.Sprintf("commit message must be non-empty and no longer than %d bytes", maxGitCommitMessageBytes), false, nil)
	}
	if request.ExpectedIndexSnapshotID == "" {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "expected_index_snapshot_id is required", false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitCommitResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitCommitResult{}, err
	}
	if status.FilesTruncated {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status is incomplete; refresh before committing", true, nil)
	}
	if status.IndexSnapshotID == "" || status.IndexSnapshotID != request.ExpectedIndexSnapshotID {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "the staged index changed; refresh and review staged files before committing", true, nil)
	}
	staged := false
	for _, file := range status.Files {
		if file.Conflicted {
			return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "resolve all conflicted files before committing", false, nil)
		}
		staged = staged || file.Staged
	}
	if !staged {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "there are no staged changes to commit", false, nil)
	}
	if !status.CommitIdentityConfigured {
		return engine.GitCommitResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "configure Git user.name and user.email before committing", false, nil)
	}
	if _, err := s.runGitWithInput(ctx, root, maxGitErrorBytes, strings.NewReader(message+"\n"), "commit", "--file", "-"); err != nil {
		return engine.GitCommitResult{}, err
	}
	commitOutput, _, err := s.runGit(ctx, root, maxGitErrorBytes, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return engine.GitCommitResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitCommitResult{}, err
	}
	return engine.GitCommitResult{
		RepositoryPath: repositoryPath,
		CommitSHA:      strings.TrimSpace(string(commitOutput)),
		Status:         refreshed,
	}, nil
}

// ResetLastCommitSoft implements git reset --soft HEAD~1. It moves the
// current branch/ref back one commit while preserving both the index and
// working tree, so the removed commit's changes become staged.
func (s *Service) ResetLastCommitSoft(ctx context.Context, request engine.ResetSoftGitCommitRequest) (engine.GitMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitMutationResult{}, err
	}
	if request.ExpectedHeadCommitSHA == "" || request.ExpectedStatusSnapshotID == "" || request.ExpectedIndexSnapshotID == "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument,
			"expected_head_commit_sha, expected_status_snapshot_id and expected_index_snapshot_id are required", false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	if status.FilesTruncated || status.StatusSnapshotID == "" || status.IndexSnapshotID == "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition,
			"repository status or index is incomplete; refresh before undoing the latest commit", true, nil)
	}
	if status.StatusSnapshotID != request.ExpectedStatusSnapshotID ||
		status.IndexSnapshotID != request.ExpectedIndexSnapshotID ||
		status.HeadCommitSHA != request.ExpectedHeadCommitSHA {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition,
			"repository, index or latest commit changed; refresh before undoing the latest commit", true, nil)
	}
	if status.Operation != "" {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition,
			"finish the current Git operation before undoing the latest commit", false, nil)
	}
	for _, file := range status.Files {
		if file.Conflicted {
			return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition,
				"resolve conflicted files before undoing the latest commit", false, nil)
		}
	}
	if !status.HeadHasParent {
		return engine.GitMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition,
			"the initial commit has no parent and cannot be undone with HEAD~1", false, nil)
	}

	if _, _, err := s.runGit(ctx, root, maxGitErrorBytes, "reset", "--soft", "HEAD~1"); err != nil {
		return engine.GitMutationResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitMutationResult{}, err
	}
	return engine.GitMutationResult{RepositoryPath: repositoryPath, Status: refreshed}, nil
}

func hashSnapshotParts(parts ...string) string {
	hasher := sha256.New()
	for _, part := range parts {
		_, _ = hasher.Write([]byte(part))
		_, _ = hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

func snapshotBytes(value []byte) string {
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func combineSnapshotIDs(values ...string) string {
	return hashSnapshotParts(values...)
}

func workingTreePathSnapshot(ctx context.Context, path string) (string, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return hashSnapshotParts("missing"), nil
	}
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, readErr := os.Readlink(path)
		if readErr != nil {
			return "", readErr
		}
		return hashSnapshotParts("symlink", target), nil
	}
	if !info.Mode().IsRegular() || info.Size() > maxDiscardSnapshotBytes {
		return "", nil
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	buffer := make([]byte, 64*1024)
	for {
		if ctxErr := contextServiceError(ctx); ctxErr != nil {
			return "", ctxErr
		}
		count, readErr := file.Read(buffer)
		if count > 0 {
			_, _ = hasher.Write(buffer[:count])
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", readErr
		}
	}
	after, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, after) || info.Size() != after.Size() || !info.ModTime().Equal(after.ModTime()) {
		return "", errors.New("file changed while its discard snapshot was being calculated")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func (s *Service) ready(ctx context.Context) error {
	if err := contextServiceError(ctx); err != nil {
		return err
	}
	if s == nil || s.workspace == nil || strings.TrimSpace(s.workspace.Root) == "" {
		return engine.NewServiceError(engine.CodeUnavailable, "Git service has no active workspace", false, nil)
	}
	if s.gitBinary == "" {
		return engine.NewServiceError(engine.CodeUnavailable, "Git is not installed or is not available on PATH", false, nil)
	}
	return nil
}

func contextServiceError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	switch ctx.Err() {
	case nil:
		return nil
	case context.Canceled:
		return engine.NewServiceError(engine.CodeCancelled, "Git request was cancelled", false, ctx.Err())
	default:
		return engine.NewServiceError(engine.CodeDeadlineExceeded, "Git request exceeded its time limit", true, ctx.Err())
	}
}

func (s *Service) repositoryRoot(ctx context.Context, repositoryPath string) (string, string, error) {
	requestPath := repositoryPath
	if requestPath == "" {
		requestPath = "."
	}
	if filepath.IsAbs(requestPath) || filepath.VolumeName(requestPath) != "" {
		return "", "", engine.NewServiceError(engine.CodeInvalidArgument, "repository_path must be relative to the workspace", false, nil)
	}
	resolved, err := s.workspace.Resolve(filepath.FromSlash(requestPath), true)
	if err != nil {
		return "", "", engine.NewServiceError(engine.CodeInvalidArgument, "repository_path is invalid or outside the workspace", false, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", "", engine.NewServiceError(engine.CodeNotFound, "repository path was not found", false, err)
	}
	return s.discoverRepository(ctx, resolved)
}

func (s *Service) discoverRepository(ctx context.Context, candidate string) (string, string, error) {
	output, _, err := s.runGit(ctx, candidate, maxGitErrorBytes, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	root := strings.TrimSuffix(strings.TrimSuffix(string(output), "\n"), "\r")
	if root == "" {
		return "", "", engine.NewServiceError(engine.CodeFailedPrecondition, "selected path is not inside a Git repository", false, nil)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", engine.NewServiceError(engine.CodeFailedPrecondition, "Git repository root could not be resolved", false, err)
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil || !within(s.workspace.Root, canonical) {
		return "", "", engine.NewServiceError(engine.CodePermissionDenied, "Git repository resolves outside the active workspace", false, err)
	}
	relative, err := filepath.Rel(s.workspace.Root, canonical)
	if err != nil {
		return "", "", engine.NewServiceError(engine.CodePermissionDenied, "Git repository is outside the active workspace", false, err)
	}
	return canonical, filepath.ToSlash(relative), nil
}

func (s *Service) repositoryRelativePath(repositoryRoot, requested string) (string, error) {
	value := requested
	if value == "" || filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
		return "", engine.NewServiceError(engine.CodeInvalidArgument, "diff path must be relative to the selected repository", false, nil)
	}
	clean := filepath.Clean(filepath.FromSlash(value))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path must remain inside the selected repository", false, nil)
	}
	candidate := filepath.Join(repositoryRoot, clean)

	// Resolve an existing leaf (including a symlink) and reject targets outside
	// the selected repository. If the leaf does not exist yet, resolve its
	// nearest existing parent so a symlinked directory cannot redirect the
	// Git pathspec into another repository or outside the workspace.
	resolved, err := filepath.EvalSymlinks(candidate)
	if err == nil {
		if !within(repositoryRoot, resolved) || !within(s.workspace.Root, resolved) {
			return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path resolves outside the selected repository", false, nil)
		}
		return filepath.ToSlash(clean), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path could not be safely resolved", false, err)
	}

	parent := filepath.Dir(candidate)
	for {
		resolvedParent, evalErr := filepath.EvalSymlinks(parent)
		if evalErr == nil {
			if !within(repositoryRoot, resolvedParent) || !within(s.workspace.Root, resolvedParent) {
				return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path parent resolves outside the selected repository", false, nil)
			}
			break
		}
		if !errors.Is(evalErr, os.ErrNotExist) {
			return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path parent could not be safely resolved", false, evalErr)
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "", engine.NewServiceError(engine.CodePermissionDenied, "diff path parent could not be resolved", false, nil)
		}
		parent = next
	}
	return filepath.ToSlash(clean), nil
}

func within(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func (s *Service) isLinkedWorktree(ctx context.Context, root string, markerInfo fs.FileInfo) bool {
	if markerInfo == nil || !markerInfo.Mode().IsRegular() {
		return false
	}
	// Submodules also use a .git file, but Git reports their containing
	// superproject. A linked worktree has a separate gitdir and no superproject.
	output, _, err := s.runGit(ctx, root, maxGitErrorBytes, "rev-parse", "--show-superproject-working-tree")
	return err == nil && len(bytes.TrimSpace(output)) == 0
}

func (s *Service) repositoryLock(root string) *sync.Mutex {
	s.lockMu.Lock()
	defer s.lockMu.Unlock()
	lock := s.locks[root]
	if lock == nil {
		lock = &sync.Mutex{}
		s.locks[root] = lock
	}
	return lock
}

type boundedBuffer struct {
	buffer    bytes.Buffer
	limit     int
	total     int64
	truncated bool
	digest    hash.Hash
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
	if b.digest == nil {
		b.digest = sha256.New()
	}
	_, _ = b.digest.Write(value)
	b.total += int64(len(value))
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(value) > remaining {
			_, _ = b.buffer.Write(value[:remaining])
			b.truncated = true
		} else {
			_, _ = b.buffer.Write(value)
		}
	} else if len(value) > 0 {
		b.truncated = true
	}
	return len(value), nil
}

func (b *boundedBuffer) Len() int {
	return b.buffer.Len()
}

func (b *boundedBuffer) Bytes() []byte {
	return b.buffer.Bytes()
}

func (b *boundedBuffer) String() string {
	return b.buffer.String()
}

func (b *boundedBuffer) SnapshotID() string {
	if b.digest == nil {
		b.digest = sha256.New()
	}
	return hex.EncodeToString(b.digest.Sum(nil))
}

// boundedBufferWriter exposes only io.Writer, so io.Copy cannot bypass the
// bounded buffer's accounting through bytes.Buffer fast-path methods.
type boundedBufferWriter struct {
	buffer *boundedBuffer
}

func (w boundedBufferWriter) Write(value []byte) (int, error) {
	return w.buffer.Write(value)
}

func (b *boundedBuffer) ReadFrom(reader io.Reader) (int64, error) {
	return io.Copy(boundedBufferWriter{buffer: b}, reader)
}

func (s *Service) runGit(ctx context.Context, root string, outputLimit int, arguments ...string) ([]byte, bool, error) {
	output, _, truncated, _, err := s.runGitAllowExitStats(ctx, root, outputLimit, nil, arguments...)
	return output, truncated, err
}

func (s *Service) runGitAllowExit(ctx context.Context, root string, outputLimit int, acceptedExitCodes []int, arguments ...string) ([]byte, bool, error) {
	output, _, truncated, _, err := s.runGitAllowExitStats(ctx, root, outputLimit, acceptedExitCodes, arguments...)
	return output, truncated, err
}

func (s *Service) runGitWithInput(ctx context.Context, root string, outputLimit int, input io.Reader, arguments ...string) ([]byte, error) {
	output, _, _, _, err := s.runGitAllowExitStatsWithInput(ctx, root, outputLimit, nil, input, arguments...)
	return output, err
}

func (s *Service) runGitAllowExitStats(ctx context.Context, root string, outputLimit int, acceptedExitCodes []int, arguments ...string) ([]byte, int64, bool, string, error) {
	return s.runGitAllowExitStatsWithInput(ctx, root, outputLimit, acceptedExitCodes, nil, arguments...)
}

func (s *Service) runGitAllowExitStatsWithInput(
	ctx context.Context,
	root string,
	outputLimit int,
	acceptedExitCodes []int,
	input io.Reader,
	arguments ...string,
) ([]byte, int64, bool, string, error) {
	base := []string{"--no-pager", "-C", root, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}
	base = append(base, arguments...)
	command := exec.CommandContext(ctx, s.gitBinary, base...)
	command.Env = gitEnvironment()
	command.Stdin = input
	stdout := &boundedBuffer{limit: outputLimit}
	stderr := &boundedBuffer{limit: maxGitErrorBytes}
	command.Stdout = stdout
	command.Stderr = stderr
	err := command.Run()
	if err == nil {
		return stdout.Bytes(), stdout.total, stdout.truncated, stdout.SnapshotID(), nil
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		for _, accepted := range acceptedExitCodes {
			if exitError.ExitCode() == accepted {
				return stdout.Bytes(), stdout.total, stdout.truncated, stdout.SnapshotID(), nil
			}
		}
	}
	if ctxErr := contextServiceError(ctx); ctxErr != nil {
		return nil, 0, false, "", ctxErr
	}
	message := strings.ToLower(strings.TrimSpace(stderr.String()))
	switch {
	case strings.Contains(message, "dubious ownership") || strings.Contains(message, "safe.directory"):
		return nil, 0, false, "", engine.NewServiceError(engine.CodePermissionDenied, "Git refused to inspect this repository because its ownership is not trusted", false, err)
	case strings.Contains(message, "not a git repository"):
		return nil, 0, false, "", engine.NewServiceError(engine.CodeFailedPrecondition, "selected path is not inside a Git repository", false, err)
	case strings.Contains(message, "permission denied") || strings.Contains(message, "operation not permitted"):
		return nil, 0, false, "", engine.NewServiceError(engine.CodePermissionDenied, "Git cannot access the selected repository", false, err)
	case errors.Is(err, exec.ErrNotFound):
		return nil, 0, false, "", engine.NewServiceError(engine.CodeUnavailable, "Git is not installed or is not available on PATH", false, err)
	default:
		detail := strings.TrimSpace(stderr.String())
		errorMessage := "Git could not complete the repository request"
		if detail != "" {
			errorMessage = "Git could not complete the repository request: " + detail
		}
		return nil, 0, false, "", engine.NewServiceError(engine.CodeFailedPrecondition, errorMessage, false, err)
	}
}

func gitEnvironment() []string {
	values := make([]string, 0, len(os.Environ())+3)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		// Git repository-selection and command-control variables must not redirect
		// a workspace-scoped request to another index, worktree or executable.
		if strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			continue
		}
		values = append(values, entry)
	}
	return append(values,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_PAGER=cat",
	)
}

func parseStatus(output []byte, truncated bool) engine.GitStatus {
	status := engine.GitStatus{Files: make([]engine.GitFileStatus, 0)}
	text := string(output)
	complete := strings.HasSuffix(text, "\x00")
	records := strings.Split(text, "\x00")
	if !complete && len(records) > 0 {
		records = records[:len(records)-1]
		truncated = true
	}
	for index := 0; index < len(records); index++ {
		record := records[index]
		if record == "" {
			continue
		}
		if strings.HasPrefix(record, "# ") {
			switch {
			case strings.HasPrefix(record, "# branch.head "):
				branch := strings.TrimPrefix(record, "# branch.head ")
				status.Detached = branch == "(detached)"
				if !status.Detached {
					status.Branch = strings.ToValidUTF8(branch, "�")
				}
			case strings.HasPrefix(record, "# branch.upstream "):
				status.Upstream = strings.ToValidUTF8(strings.TrimPrefix(record, "# branch.upstream "), "�")
			case strings.HasPrefix(record, "# branch.ab "):
				fields := strings.Fields(strings.TrimPrefix(record, "# branch.ab "))
				if len(fields) == 2 {
					ahead, aheadErr := strconv.Atoi(strings.TrimPrefix(fields[0], "+"))
					behind, behindErr := strconv.Atoi(strings.TrimPrefix(fields[1], "-"))
					if aheadErr == nil && behindErr == nil {
						status.Ahead = ahead
						status.Behind = behind
						status.AheadBehindKnown = true
					}
				}
			}
			continue
		}
		if len(status.Files) >= maxStatusFileEntries {
			truncated = true
			break
		}
		file, consumesOriginal, ok := parseStatusRecord(record)
		if !ok {
			continue
		}
		if consumesOriginal && index+1 < len(records) {
			file.OriginalPath = strings.ToValidUTF8(records[index+1], "�")
			index++
		}
		status.Files = append(status.Files, file)
	}
	status.FilesTruncated = truncated
	status.Clean = len(status.Files) == 0 && !truncated
	return status
}

func parseStatusRecord(record string) (engine.GitFileStatus, bool, bool) {
	if strings.HasPrefix(record, "? ") {
		return engine.GitFileStatus{
			Path:        strings.ToValidUTF8(strings.TrimPrefix(record, "? "), "�"),
			IndexStatus: "?", WorktreeStatus: "?", Untracked: true,
		}, false, true
	}
	kind := record[:1]
	var parts []string
	switch kind {
	case "1":
		parts = strings.SplitN(record, " ", 9)
	case "2":
		parts = strings.SplitN(record, " ", 10)
	case "u":
		parts = strings.SplitN(record, " ", 11)
	default:
		return engine.GitFileStatus{}, false, false
	}
	pathIndex := map[string]int{"1": 8, "2": 9, "u": 10}[kind]
	if len(parts) <= pathIndex || len(parts[1]) != 2 {
		return engine.GitFileStatus{}, false, false
	}
	x, y := parts[1][0], parts[1][1]
	file := engine.GitFileStatus{
		Path:           strings.ToValidUTF8(parts[pathIndex], "�"),
		IndexStatus:    string(x),
		WorktreeStatus: string(y),
		Staged:         x != '.',
		Unstaged:       y != '.',
		Conflicted: x == 'U' || y == 'U' || string(x)+string(y) == "DD" ||
			string(x)+string(y) == "AU" || string(x)+string(y) == "UD" ||
			string(x)+string(y) == "UA" || string(x)+string(y) == "DU" ||
			string(x)+string(y) == "AA" || string(x)+string(y) == "UU",
		Renamed: kind == "2" || x == 'R' || y == 'R' || x == 'C' || y == 'C',
		Deleted: x == 'D' || y == 'D',
	}
	return file, kind == "2", true
}

func (s *Service) hasCommitIdentity(ctx context.Context, root string) bool {
	output, _, err := s.runGit(ctx, root, maxGitErrorBytes, "var", "GIT_AUTHOR_IDENT")
	return err == nil && len(bytes.TrimSpace(output)) > 0
}

func (s *Service) operationState(ctx context.Context, root string) string {
	checks := []struct {
		path string
		name string
		dir  bool
	}{
		{"rebase-merge", "rebase", true},
		{"rebase-apply", "rebase", true},
		{"MERGE_HEAD", "merge", false},
		{"CHERRY_PICK_HEAD", "cherry-pick", false},
		{"REVERT_HEAD", "revert", false},
		{"BISECT_LOG", "bisect", false},
	}
	for _, check := range checks {
		if err := ctx.Err(); err != nil {
			return ""
		}
		value, _, err := s.runGit(ctx, root, maxGitErrorBytes, "rev-parse", "--path-format=absolute", "--git-path", check.path)
		if err != nil {
			continue
		}
		path := strings.TrimSuffix(strings.TrimSuffix(string(value), "\n"), "\r")
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		info, statErr := os.Stat(path)
		if statErr == nil && (check.dir == info.IsDir()) {
			return check.name
		}
	}
	return ""
}
