package gitservice

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ubpat16/coder/internal/engine"
)

const (
	maxGitBranches              = 256
	maxGitBranchOutputBytes     = 128 << 10
	maxGitHistoryPageSize       = 50
	maxGitHistoryOutputBytes    = 256 << 10
	maxGitHistoryFileBytes      = 64 << 10
	maxGitHistoryFilesPerCommit = 12
	maxGitHistoryCursorOffset   = 100000
)

// ListBranches returns local and remote refs without contacting a remote.
func (s *Service) ListBranches(ctx context.Context, request engine.ListGitBranchesRequest) (engine.ListGitBranchesResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.ListGitBranchesResult{}, err
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.ListGitBranchesResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()
	return s.listBranchesLocked(ctx, root, repositoryPath)
}

func (s *Service) listBranchesLocked(ctx context.Context, root, repositoryPath string) (engine.ListGitBranchesResult, error) {
	const format = "--format=%(refname)%00%(refname:short)%00%(objectname)%00%(upstream:short)%00%(HEAD)%00%(symref)"
	output, truncated, err := s.runGit(ctx, root, maxGitBranchOutputBytes,
		"for-each-ref", format, "refs/heads", "refs/remotes",
	)
	if err != nil {
		return engine.ListGitBranchesResult{}, err
	}
	result := engine.ListGitBranchesResult{
		RepositoryPath: repositoryPath,
		LocalBranches:  make([]engine.GitBranch, 0),
		RemoteBranches: make([]engine.GitBranch, 0),
		Truncated:      truncated,
	}
	lines := strings.Split(strings.TrimRight(string(output), "\r\n"), "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x00")
		if len(fields) != 6 {
			result.Truncated = true
			continue
		}
		fullRef := strings.TrimSpace(fields[0])
		name := strings.TrimSpace(fields[1])
		if fullRef == "" || name == "" {
			continue
		}
		// A remote's symbolic HEAD is a pointer, not a switchable branch.
		if fields[5] != "" || strings.HasSuffix(name, "/HEAD") {
			continue
		}
		branch := engine.GitBranch{
			Name:      strings.ToValidUTF8(name, "�"),
			CommitSHA: strings.TrimSpace(fields[2]),
			Upstream:  strings.ToValidUTF8(strings.TrimSpace(fields[3]), "�"),
			Current:   strings.TrimSpace(fields[4]) == "*",
		}
		if strings.HasPrefix(fullRef, "refs/remotes/") {
			branch.Remote = true
			result.RemoteBranches = append(result.RemoteBranches, branch)
		} else if strings.HasPrefix(fullRef, "refs/heads/") {
			result.LocalBranches = append(result.LocalBranches, branch)
		} else {
			continue
		}
		if len(result.LocalBranches)+len(result.RemoteBranches) > maxGitBranches {
			result.LocalBranches = capGitBranches(result.LocalBranches, maxGitBranches)
			result.RemoteBranches = capGitBranches(result.RemoteBranches, maxGitBranches-len(result.LocalBranches))
			result.Truncated = true
			break
		}
	}
	sort.Slice(result.LocalBranches, func(i, j int) bool {
		return result.LocalBranches[i].Name < result.LocalBranches[j].Name
	})
	sort.Slice(result.RemoteBranches, func(i, j int) bool {
		return result.RemoteBranches[i].Name < result.RemoteBranches[j].Name
	})
	return result, nil
}

func capGitBranches(branches []engine.GitBranch, limit int) []engine.GitBranch {
	if limit < 0 {
		limit = 0
	}
	if len(branches) > limit {
		return branches[:limit]
	}
	return branches
}

// CreateBranch creates a local branch at the reviewed HEAD. It does not
// switch the working tree or alter staged/unstaged files.
func (s *Service) CreateBranch(ctx context.Context, request engine.CreateGitBranchRequest) (engine.GitBranchMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	if status.FilesTruncated || status.StatusSnapshotID == "" {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status is incomplete; refresh before creating a branch", true, nil)
	}
	if status.HeadCommitSHA == "" || request.ExpectedHeadCommitSHA == "" {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "a commit is required before creating a branch", false, nil)
	}
	if status.HeadCommitSHA != request.ExpectedHeadCommitSHA {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository HEAD changed; refresh before creating a branch", true, nil)
	}
	if status.Operation != "" || hasGitConflicts(status) {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "finish the current Git operation and resolve conflicts before creating a branch", false, nil)
	}
	if err := s.validateBranchName(ctx, root, request.BranchName); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	branches, err := s.listBranchesLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	for _, branch := range branches.LocalBranches {
		if branch.Name == request.BranchName {
			return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeConflict, "a local branch with that name already exists", false, nil)
		}
	}
	if _, _, err := s.runGit(ctx, root, maxGitErrorBytes, "branch", "--", request.BranchName); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	return engine.GitBranchMutationResult{RepositoryPath: repositoryPath, Status: refreshed}, nil
}

// SwitchBranch never forces a checkout. Dirty worktree state must be reviewed
// and explicitly confirmed; Git itself remains responsible for refusing a
// switch that would overwrite local changes.
func (s *Service) SwitchBranch(ctx context.Context, request engine.SwitchGitBranchRequest) (engine.GitBranchMutationResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	if request.ExpectedStatusSnapshotID == "" || request.ExpectedIndexSnapshotID == "" || request.ExpectedHeadCommitSHA == "" {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "expected_head_commit_sha, expected_status_snapshot_id and expected_index_snapshot_id are required", false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	if status.FilesTruncated || status.StatusSnapshotID == "" {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository status is incomplete; refresh before switching branches", true, nil)
	}
	if status.HeadCommitSHA != request.ExpectedHeadCommitSHA || status.StatusSnapshotID != request.ExpectedStatusSnapshotID || status.IndexSnapshotID != request.ExpectedIndexSnapshotID {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository HEAD or working tree changed; refresh and review before switching branches", true, nil)
	}
	if status.Operation != "" || hasGitConflicts(status) {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "finish the current Git operation and resolve conflicts before switching branches", false, nil)
	}
	if err := s.validateBranchName(ctx, root, request.BranchName); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	branches, err := s.listBranchesLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	found := false
	for _, branch := range branches.LocalBranches {
		if branch.Name == request.BranchName {
			found = true
			break
		}
	}
	if !found {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeNotFound, "the selected local branch does not exist; refresh the branch list", false, nil)
	}
	if status.Branch == request.BranchName && !status.Detached {
		return engine.GitBranchMutationResult{RepositoryPath: repositoryPath, Status: status}, nil
	}
	if len(status.Files) > 0 && !request.ConfirmDirty {
		return engine.GitBranchMutationResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "review the changed and untracked files, then explicitly confirm the branch switch", false, nil)
	}
	// Do not add --discard-changes or --merge: the default Git safety checks
	// must reject a checkout that would overwrite local work.
	if _, _, err := s.runGit(ctx, root, maxGitErrorBytes, "switch", "--no-guess", "--", request.BranchName); err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	refreshed, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.GitBranchMutationResult{}, err
	}
	return engine.GitBranchMutationResult{RepositoryPath: repositoryPath, Status: refreshed}, nil
}

func (s *Service) validateBranchName(ctx context.Context, root, name string) error {
	if name == "" || len(name) > 255 || name != strings.TrimSpace(name) ||
		name == "HEAD" || strings.Contains(name, "@{") || strings.ContainsAny(name, "\x00\r\n") {
		return engine.NewServiceError(engine.CodeInvalidArgument, "branch_name is invalid", false, nil)
	}
	output, _, err := s.runGit(ctx, root, maxGitErrorBytes, "check-ref-format", "--branch", name)
	if err != nil || strings.TrimSpace(string(output)) != name {
		return engine.NewServiceError(engine.CodeInvalidArgument, "branch_name is not a valid local Git branch name", false, err)
	}
	return nil
}

func hasGitConflicts(status engine.GitStatus) bool {
	for _, file := range status.Files {
		if file.Conflicted {
			return true
		}
	}
	return false
}

// ListHistory returns a stable, bounded page pinned to the HEAD SHA captured
// by its first request. The opaque cursor carries that SHA and the page offset.
func (s *Service) ListHistory(ctx context.Context, request engine.ListGitHistoryRequest) (engine.ListGitHistoryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := s.ready(ctx); err != nil {
		return engine.ListGitHistoryResult{}, err
	}
	limit := request.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > maxGitHistoryPageSize {
		return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeInvalidArgument, fmt.Sprintf("limit must be between 1 and %d", maxGitHistoryPageSize), false, nil)
	}
	root, repositoryPath, err := s.repositoryRoot(ctx, request.RepositoryPath)
	if err != nil {
		return engine.ListGitHistoryResult{}, err
	}
	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

	status, err := s.getStatusLocked(ctx, root, repositoryPath)
	if err != nil {
		return engine.ListGitHistoryResult{}, err
	}
	headSHA := status.HeadCommitSHA
	offset := 0
	if request.Cursor != "" {
		headSHA, offset, err = decodeGitHistoryCursor(request.Cursor, repositoryPath)
		if err != nil {
			return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "history cursor is invalid", false, err)
		}
		if offset > maxGitHistoryCursorOffset {
			return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "history page limit has been reached; refresh history to start again", false, nil)
		}
		if currentHead := status.HeadCommitSHA; currentHead == "" {
			return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "repository HEAD changed; refresh history", true, nil)
		}
		mergeBase, _, mergeErr := s.runGit(ctx, root, maxGitErrorBytes, "merge-base", headSHA, "HEAD")
		if mergeErr != nil || strings.TrimSpace(string(mergeBase)) != headSHA {
			return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "the history snapshot is no longer reachable; refresh history", true, mergeErr)
		}
	} else if headSHA == "" {
		return engine.ListGitHistoryResult{
			RepositoryPath: repositoryPath,
			Commits:        []engine.GitCommitSummary{},
		}, nil
	}
	if !validGitObjectID(headSHA) {
		return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "history cursor does not contain a valid commit identity", false, nil)
	}
	arguments := []string{
		"log", "--no-show-signature", "--format=format:%x1e%H%x00%h%x00%an%x00%aI%x00%s",
		fmt.Sprintf("--max-count=%d", limit+1),
		fmt.Sprintf("--skip=%d", offset),
		headSHA,
	}
	output, truncated, err := s.runGit(ctx, root, maxGitHistoryOutputBytes, arguments...)
	if err != nil {
		return engine.ListGitHistoryResult{}, err
	}
	if truncated {
		return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "Git history output exceeded the inspection limit; narrow the request", false, nil)
	}
	commits, err := parseGitHistory(output)
	if err != nil {
		return engine.ListGitHistoryResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "Git returned an unreadable history response", false, err)
	}
	hasMore := len(commits) > limit
	if hasMore {
		commits = commits[:limit]
	}
	for index := range commits {
		files, count, filesTruncated, fileErr := s.commitChangedFiles(ctx, root, commits[index].SHA)
		if fileErr != nil {
			return engine.ListGitHistoryResult{}, fileErr
		}
		commits[index].Files = files
		commits[index].ChangedFiles = count
		commits[index].FilesTruncated = filesTruncated
	}
	result := engine.ListGitHistoryResult{
		RepositoryPath: repositoryPath,
		Commits:        commits,
		HasMore:        hasMore,
	}
	if hasMore && len(commits) > 0 {
		result.NextCursor = encodeGitHistoryCursor(repositoryPath, headSHA, offset+len(commits))
	}
	return result, nil
}

func parseGitHistory(output []byte) ([]engine.GitCommitSummary, error) {
	records := bytes.Split(output, []byte{0x1e})
	commits := make([]engine.GitCommitSummary, 0, len(records))
	for _, record := range records {
		record = bytes.Trim(record, "\r\n")
		if len(record) == 0 {
			continue
		}
		fields := bytes.SplitN(record, []byte{0}, 5)
		if len(fields) != 5 {
			return nil, fmt.Errorf("history record has %d fields", len(fields))
		}
		sha := strings.TrimSpace(string(fields[0]))
		shortSHA := strings.TrimSpace(string(fields[1]))
		if !validGitObjectID(sha) || shortSHA == "" {
			return nil, fmt.Errorf("history record has an invalid commit ID")
		}
		commits = append(commits, engine.GitCommitSummary{
			SHA:        sha,
			ShortSHA:   shortSHA,
			Author:     truncateGitText(strings.ToValidUTF8(string(fields[2]), "�"), 128),
			AuthoredAt: strings.TrimSpace(string(fields[3])),
			Subject:    truncateGitText(strings.ToValidUTF8(strings.TrimSpace(string(fields[4])), "�"), 512),
			Files:      make([]string, 0),
		})
	}
	return commits, nil
}

func (s *Service) commitChangedFiles(ctx context.Context, root, commitSHA string) ([]string, int, bool, error) {
	output, truncated, err := s.runGit(ctx, root, maxGitHistoryFileBytes,
		"diff-tree", "--root", "-m", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", commitSHA,
	)
	if err != nil {
		return nil, 0, false, err
	}
	files := make([]string, 0, maxGitHistoryFilesPerCommit)
	seen := make(map[string]struct{})
	count := 0
	for _, raw := range bytes.Split(output, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		path := strings.ToValidUTF8(string(raw), "�")
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		count++
		if len(files) < maxGitHistoryFilesPerCommit {
			files = append(files, truncateGitText(path, 512))
		}
	}
	filesTruncated := truncated || count > maxGitHistoryFilesPerCommit
	return files, count, filesTruncated, nil
}

func validGitObjectID(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}

func encodeGitHistoryCursor(repositoryPath, headSHA string, offset int) string {
	value := repositoryPath + "\x00" + headSHA + ":" + strconv.Itoa(offset)
	return base64.RawURLEncoding.EncodeToString([]byte(value))
}

func decodeGitHistoryCursor(cursor, expectedRepositoryPath string) (string, int, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, err
	}
	repositoryPath, remainder, found := strings.Cut(string(decoded), "\x00")
	if !found || repositoryPath != expectedRepositoryPath {
		return "", 0, fmt.Errorf("history cursor belongs to another repository")
	}
	headSHA, offsetText, found := strings.Cut(remainder, ":")
	if !found || !validGitObjectID(headSHA) {
		return "", 0, fmt.Errorf("history cursor is malformed")
	}
	offset, err := strconv.Atoi(offsetText)
	if err != nil || offset < 0 {
		return "", 0, fmt.Errorf("history cursor offset is invalid")
	}
	return headSHA, offset, nil
}

func truncateGitText(value string, maximumRunes int) string {
	if maximumRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maximumRunes {
		return value
	}
	return string(runes[:maximumRunes])
}
