// Package gitservice provides one workspace-scoped, read-only Git boundary
// shared by Coder Agent and host RPC adapters.
package gitservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	maxRepositoryCount     = 128
	maxRepositoryWalkDirs  = 20000
	maxRepositoryWalkDepth = 16
	maxStatusOutputBytes   = 2 << 20
	maxStatusFileEntries   = 2000
	maxDiffOutputBytes     = 1 << 20
	maxGitErrorBytes       = 8 << 10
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

	output, truncated, err := s.runGit(ctx, root, maxStatusOutputBytes,
		"status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all",
	)
	if err != nil {
		return engine.GitStatus{}, err
	}
	status := parseStatus(output, truncated)
	status.RepositoryPath = repositoryPath
	status.CommitIdentityConfigured = s.hasCommitIdentity(ctx, root)
	status.Operation = s.operationState(ctx, root)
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
	if request.ContextLines < 0 || request.ContextLines > 20 {
		return engine.GitDiff{}, engine.NewServiceError(engine.CodeInvalidArgument, "context_lines must be between 0 and 20", false, nil)
	}
	contextLines := request.ContextLines
	if contextLines == 0 {
		contextLines = 3
	}
	relativePath := ""
	if request.Path != "" {
		relativePath, err = s.repositoryRelativePath(root, request.Path)
		if err != nil {
			return engine.GitDiff{}, err
		}
	}

	lock := s.repositoryLock(root)
	lock.Lock()
	defer lock.Unlock()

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

	output, totalBytes, truncated, err := s.runGitAllowExitStats(ctx, root, maxDiffOutputBytes, []int{1}, arguments...)
	if err != nil {
		return engine.GitDiff{}, err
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
	}, nil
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
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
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

// boundedBufferWriter deliberately exposes only io.Writer, ensuring all bytes
// copied by ReadFrom pass through boundedBuffer.Write.
type boundedBufferWriter struct {
	buffer *boundedBuffer
}

func (w boundedBufferWriter) Write(value []byte) (int, error) {
	return w.buffer.Write(value)
}

// ReadFrom is used by os/exec's io.Copy when command output is piped into this
// buffer. The non-embedding design also prevents bytes.Buffer's promoted
// WriteString and WriteTo fast paths from bypassing the bounded Write method.
func (b *boundedBuffer) ReadFrom(reader io.Reader) (int64, error) {
	return io.Copy(boundedBufferWriter{buffer: b}, reader)
}

func (s *Service) runGit(ctx context.Context, root string, outputLimit int, arguments ...string) ([]byte, bool, error) {
	output, _, truncated, err := s.runGitAllowExitStats(ctx, root, outputLimit, nil, arguments...)
	return output, truncated, err
}

func (s *Service) runGitAllowExit(ctx context.Context, root string, outputLimit int, acceptedExitCodes []int, arguments ...string) ([]byte, bool, error) {
	output, _, truncated, err := s.runGitAllowExitStats(ctx, root, outputLimit, acceptedExitCodes, arguments...)
	return output, truncated, err
}

func (s *Service) runGitAllowExitStats(ctx context.Context, root string, outputLimit int, acceptedExitCodes []int, arguments ...string) ([]byte, int64, bool, error) {
	base := []string{"--no-pager", "-C", root, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}
	base = append(base, arguments...)
	command := exec.CommandContext(ctx, s.gitBinary, base...)
	command.Env = gitEnvironment()
	stdout := &boundedBuffer{limit: outputLimit}
	stderr := &boundedBuffer{limit: maxGitErrorBytes}
	command.Stdout = stdout
	command.Stderr = stderr
	err := command.Run()
	if err == nil {
		return stdout.Bytes(), stdout.total, stdout.truncated, nil
	}
	if exitError, ok := err.(*exec.ExitError); ok {
		for _, accepted := range acceptedExitCodes {
			if exitError.ExitCode() == accepted {
				return stdout.Bytes(), stdout.total, stdout.truncated, nil
			}
		}
	}
	if ctxErr := contextServiceError(ctx); ctxErr != nil {
		return nil, 0, false, ctxErr
	}
	message := strings.ToLower(strings.TrimSpace(stderr.String()))
	switch {
	case strings.Contains(message, "dubious ownership") || strings.Contains(message, "safe.directory"):
		return nil, 0, false, engine.NewServiceError(engine.CodePermissionDenied, "Git refused to inspect this repository because its ownership is not trusted", false, err)
	case strings.Contains(message, "not a git repository"):
		return nil, 0, false, engine.NewServiceError(engine.CodeFailedPrecondition, "selected path is not inside a Git repository", false, err)
	case strings.Contains(message, "permission denied") || strings.Contains(message, "operation not permitted"):
		return nil, 0, false, engine.NewServiceError(engine.CodePermissionDenied, "Git cannot access the selected repository", false, err)
	case errors.Is(err, exec.ErrNotFound):
		return nil, 0, false, engine.NewServiceError(engine.CodeUnavailable, "Git is not installed or is not available on PATH", false, err)
	default:
		return nil, 0, false, engine.NewServiceError(engine.CodeFailedPrecondition, "Git could not complete the read-only repository request", false, err)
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
			Path: strings.ToValidUTF8(strings.TrimPrefix(record, "? "), "�"),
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
		Conflicted:     x == 'U' || y == 'U' || string(x)+string(y) == "DD" ||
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
