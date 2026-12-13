package gitservice

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/workspace"
)

func initTestRepository(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "init", "-q")
	runGitSetup(t, root, "config", "user.name", "Coder Test")
	runGitSetup(t, root, "config", "user.email", "coder-test@example.invalid")
}

func runGitSetup(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = root
	// Match the service's sanitized environment so ambient GIT_DIR,
	// GIT_WORK_TREE, GIT_INDEX_FILE, and GIT_CONFIG_* overrides cannot make
	// fixture setup target a different repository or index than the service.
	command.Env = gitEnvironment()
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func newTestService(t *testing.T, root string) *Service {
	t.Helper()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	service := New(w)
	if service.gitBinary == "" {
		t.Skip("Git executable is unavailable")
	}
	return service
}

func TestListRepositoriesFindsNestedReposAndLinkedWorktrees(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "root.txt"), []byte("root\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "root.txt")
	runGitSetup(t, root, "commit", "-qm", "root commit")

	nested := filepath.Join(root, "packages", "nested")
	initTestRepository(t, nested)

	submoduleSource := t.TempDir()
	initTestRepository(t, submoduleSource)
	if err := os.WriteFile(filepath.Join(submoduleSource, "module.txt"), []byte("submodule\\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, submoduleSource, "add", "module.txt")
	runGitSetup(t, submoduleSource, "commit", "-qm", "submodule commit")
	runGitSetup(t, root, "-c", "protocol.file.allow=always", "submodule", "add", "-q", submoduleSource, "modules/submodule")

	worktree := filepath.Join(root, ".worktrees", "linked")
	if err := os.MkdirAll(filepath.Dir(worktree), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "worktree", "add", "-qb", "linked-worktree", worktree, "HEAD")

	service := newTestService(t, root)
	result, err := service.ListRepositories(context.Background(), engine.ListGitRepositoriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]engine.GitRepository{}
	for _, repository := range result.Repositories {
		found[repository.Path] = repository
	}
	if _, ok := found["."]; !ok {
		t.Fatalf("workspace-root repository missing from %#v", result.Repositories)
	}
	if _, ok := found["packages/nested"]; !ok {
		t.Fatalf("nested repository missing from %#v", result.Repositories)
	}
	if repository, ok := found[".worktrees/linked"]; !ok || !repository.IsWorktree {
		t.Fatalf("linked worktree missing or not identified: %#v", repository)
	}
	if repository, ok := found["modules/submodule"]; !ok || repository.IsWorktree {
		t.Fatalf("submodule was misidentified as a linked worktree: %#v", repository)
	}
}

func TestStatusReportsStagedUnstagedUntrackedAndRenamedFiles(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	for name, value := range map[string]string{
		"modified.txt": "original\n",
		"rename.txt":   "rename me\n",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runGitSetup(t, root, "add", ".")
	runGitSetup(t, root, "commit", "-qm", "initial")

	if err := os.WriteFile(filepath.Join(root, "modified.txt"), []byte("working tree change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "staged.txt")
	runGitSetup(t, root, "mv", "rename.txt", "renamed.txt")
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	service := newTestService(t, root)
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if status.Clean || status.Branch == "" {
		t.Fatalf("unexpected repository summary: %#v", status)
	}
	files := map[string]engine.GitFileStatus{}
	for _, file := range status.Files {
		files[file.Path] = file
	}
	if !files["modified.txt"].Unstaged {
		t.Fatalf("unstaged file missing: %#v", files)
	}
	if !files["staged.txt"].Staged {
		t.Fatalf("staged file missing: %#v", files)
	}
	if !files["untracked.txt"].Untracked {
		t.Fatalf("untracked file missing: %#v", files)
	}
	if renamed, ok := files["renamed.txt"]; !ok || !renamed.Renamed || renamed.OriginalPath != "rename.txt" {
		t.Fatalf("rename metadata missing: %#v", files)
	}
}

func TestBoundedBufferEnforcesLimitThroughReaderFrom(t *testing.T) {
	const limit = 8
	payload := "0123456789abcdef"
	buffer := &boundedBuffer{limit: limit}

	// LimitedReader does not implement io.WriterTo, so io.Copy must use
	// boundedBuffer.ReadFrom just as os/exec does for its pipe reader.
	copied, err := io.Copy(buffer, io.LimitReader(strings.NewReader(payload), int64(len(payload))))
	if err != nil {
		t.Fatal(err)
	}
	if copied != int64(len(payload)) {
		t.Fatalf("copied bytes = %d, want %d", copied, len(payload))
	}
	if buffer.total != int64(len(payload)) {
		t.Fatalf("total bytes = %d, want %d", buffer.total, len(payload))
	}
	if buffer.Len() != limit {
		t.Fatalf("stored bytes = %d, want limit %d", buffer.Len(), limit)
	}
	if !buffer.truncated {
		t.Fatal("buffer should report truncation")
	}
}

func TestBoundedBufferWriteStringUsesBoundedWrite(t *testing.T) {
	const limit = 5
	buffer := &boundedBuffer{limit: limit}
	payload := "abcdefgh"

	written, err := io.WriteString(buffer, payload)
	if err != nil {
		t.Fatal(err)
	}
	if written != len(payload) {
		t.Fatalf("written bytes = %d, want %d", written, len(payload))
	}
	if buffer.total != int64(len(payload)) {
		t.Fatalf("total bytes = %d, want %d", buffer.total, len(payload))
	}
	if buffer.Len() != limit || !buffer.truncated {
		t.Fatalf("buffer state = len %d, truncated %v; want len %d and truncated",
			buffer.Len(), buffer.truncated, limit)
	}
}

func TestDiffSupportsTrackedAndUntrackedFilesAndBoundsOutput(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	// Ignore user-level excludes so this test always treats large.txt as untracked.
	excludes := filepath.Join(t.TempDir(), "empty-gitignore")
	if err := os.WriteFile(excludes, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "config", "core.excludesFile", excludes)
	tracked := filepath.Join(root, "tracked.txt")
	if err := os.WriteFile(tracked, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "tracked.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	if err := os.WriteFile(tracked, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("new file content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	service := newTestService(t, root)
	trackedDiff, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", Path: "tracked.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(trackedDiff.Content, "+after") {
		t.Fatalf("tracked diff did not contain the changed line: %q", trackedDiff.Content)
	}
	untrackedDiff, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", Path: "untracked.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(untrackedDiff.Content, "+new file content") {
		t.Fatalf("untracked diff did not contain the new line: %q", untrackedDiff.Content)
	}

	large := strings.Repeat(strings.Repeat("x", 1024)+"\n", 1400)
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(large), 0o644); err != nil {
		t.Fatal(err)
	}
	// Force-stage the fixture so host-specific ignore templates cannot hide it.
	// Untracked-file diff rendering is covered separately above.
	runGitSetup(t, root, "add", "-f", "large.txt")
	stagedStat := runGitSetup(t, root, "diff", "--cached", "--numstat", "--", "large.txt")
	if stagedStat == "" {
		t.Fatal("large diff fixture was not staged: git diff --cached --numstat returned no output")
	}
	largeDiff, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", Path: "large.txt", Staged: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !largeDiff.Truncated {
		t.Fatalf("large diff should be truncated, got %d bytes", largeDiff.Bytes)
	}
	if len(largeDiff.Content) > maxDiffOutputBytes {
		t.Fatalf("diff exceeded limit: %d", len(largeDiff.Content))
	}
}

func TestStageAndUnstagePathsUseFreshStatusAndLiteralPathspecs(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "initial.txt"), []byte("initial\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "initial.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")

	selectedPath := "-leading-dash.txt"
	if err := os.WriteFile(filepath.Join(root, selectedPath), []byte("new file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if before.StatusSnapshotID == "" {
		t.Fatal("status snapshot ID is required for safe mutations")
	}

	_, err = service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{"../outside.txt"},
		ExpectedStatusSnapshotID: before.StatusSnapshotID, ExpectedIndexSnapshotID: before.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodePermissionDenied) {
		t.Fatalf("traversal stage error = %v, want permission_denied", err)
	}

	staged, err := service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{selectedPath}, ExpectedStatusSnapshotID: before.StatusSnapshotID, ExpectedIndexSnapshotID: before.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	file := findGitFileStatus(t, staged.Status, selectedPath)
	if !file.Staged || file.Untracked {
		t.Fatalf("staged file status = %#v", file)
	}

	_, err = service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{selectedPath}, ExpectedStatusSnapshotID: before.StatusSnapshotID, ExpectedIndexSnapshotID: before.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale stage request error = %v, want failed_precondition", err)
	}

	// Re-stage updated contents of the same path. The status and index
	// snapshots are both refreshed; now deliberately combine the fresh status
	// token with the old index token to prove the index guard is independent.
	if err := os.WriteFile(filepath.Join(root, selectedPath), []byte("newer staged content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "-f", "--", selectedPath)
	updatedIndexStatus, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if updatedIndexStatus.IndexSnapshotID == staged.Status.IndexSnapshotID {
		t.Fatal("index snapshot did not change after re-staging different contents")
	}
	_, err = service.UnstagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{selectedPath},
		ExpectedStatusSnapshotID: updatedIndexStatus.StatusSnapshotID,
		ExpectedIndexSnapshotID:  staged.Status.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale index unstage error = %v, want failed_precondition", err)
	}

	unstaged, err := service.UnstagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{selectedPath},
		ExpectedStatusSnapshotID: updatedIndexStatus.StatusSnapshotID,
		ExpectedIndexSnapshotID:  updatedIndexStatus.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	file = findGitFileStatus(t, unstaged.Status, selectedPath)
	if !file.Untracked || file.Staged {
		t.Fatalf("unstaged new file status = %#v", file)
	}
	if _, err := os.Stat(filepath.Join(root, selectedPath)); err != nil {
		t.Fatalf("unstaging removed the working-tree file: %v", err)
	}
}

func TestStageAndUnstageMultiplePathsInOneRequest(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "baseline.txt"), []byte("baseline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "baseline.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	paths := []string{"first.txt", "nested/second file.txt"}
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(path)), []byte(path+" content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath:           ".",
		Paths:                    paths,
		ExpectedStatusSnapshotID: before.StatusSnapshotID,
		ExpectedIndexSnapshotID:  before.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		file := findGitFileStatus(t, staged.Status, path)
		if !file.Staged || file.Untracked {
			t.Fatalf("path %q was not staged by the group request: %#v", path, file)
		}
	}

	unstaged, err := service.UnstagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath:           ".",
		Paths:                    paths,
		ExpectedStatusSnapshotID: staged.Status.StatusSnapshotID,
		ExpectedIndexSnapshotID:  staged.Status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		file := findGitFileStatus(t, unstaged.Status, path)
		if !file.Untracked || file.Staged {
			t.Fatalf("path %q was not unstaged by the group request: %#v", path, file)
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); err != nil {
			t.Fatalf("group unstage removed %q from the working tree: %v", path, err)
		}
	}
}

func TestUnstageStagedRenameRestoresBothPaths(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "original.txt"), []byte("rename me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "original.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	runGitSetup(t, root, "mv", "original.txt", "renamed.txt")

	service := newTestService(t, root)
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	renamed := findGitFileStatus(t, status, "renamed.txt")
	if !renamed.Staged || !renamed.Renamed || renamed.OriginalPath != "original.txt" {
		t.Fatalf("staged rename status = %#v", renamed)
	}

	result, err := service.UnstagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{"renamed.txt"},
		ExpectedStatusSnapshotID: status.StatusSnapshotID,
		ExpectedIndexSnapshotID:  status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	original := findGitFileStatus(t, result.Status, "original.txt")
	newPath := findGitFileStatus(t, result.Status, "renamed.txt")
	if original.Staged || !original.Unstaged || !original.Deleted {
		t.Fatalf("original path after unstage = %#v", original)
	}
	if newPath.Staged || !newPath.Untracked {
		t.Fatalf("renamed path after unstage = %#v", newPath)
	}
	content, err := os.ReadFile(filepath.Join(root, "renamed.txt"))
	if err != nil {
		t.Fatalf("unstaging removed renamed working-tree file: %v", err)
	}
	if string(content) != "rename me\n" {
		t.Fatalf("renamed file content = %q", content)
	}
}

func TestUnstageSupportsAnUnbornRepository(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	path := "first.txt"
	if err := os.WriteFile(filepath.Join(root, path), []byte("first commit content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", path)

	service := newTestService(t, root)
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.UnstagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{path}, ExpectedStatusSnapshotID: status.StatusSnapshotID, ExpectedIndexSnapshotID:  status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	file := findGitFileStatus(t, result.Status, path)
	if !file.Untracked || file.Staged {
		t.Fatalf("unborn repository unstage status = %#v", file)
	}
	if _, err := os.Stat(filepath.Join(root, path)); err != nil {
		t.Fatalf("unborn repository unstage removed file: %v", err)
	}
}

func TestDiscardRestoresOnlyWorkingTreeAndRejectsStalePreview(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	path := "tracked.txt"
	if err := os.WriteFile(filepath.Join(root, path), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", path)
	runGitSetup(t, root, "commit", "-qm", "initial")

	service := newTestService(t, root)
	if err := os.WriteFile(filepath.Join(root, path), []byte("staged version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	initialStatus, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{path}, ExpectedStatusSnapshotID: initialStatus.StatusSnapshotID, ExpectedIndexSnapshotID: initialStatus.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, path), []byte("unstaged version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{RepositoryPath: ".", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if preview.SnapshotID == "" {
		t.Fatal("working-tree diff snapshot ID must not be empty")
	}
	discarded, err := service.DiscardChanges(context.Background(), engine.DiscardGitChangesRequest{
		RepositoryPath: ".", Path: path, ExpectedDiffSnapshotID: preview.SnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "staged version\n" {
		t.Fatalf("discarded content = %q, want staged content preserved", content)
	}
	file := findGitFileStatus(t, discarded.Status, path)
	if !file.Staged || file.Unstaged {
		t.Fatalf("discard should preserve staged state and clear only working-tree state: %#v", file)
	}

	if err := os.WriteFile(filepath.Join(root, path), []byte("previewed content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stalePreview, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{RepositoryPath: ".", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, path), []byte("newer content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = service.DiscardChanges(context.Background(), engine.DiscardGitChangesRequest{
		RepositoryPath: ".", Path: path, ExpectedDiffSnapshotID: stalePreview.SnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale discard error = %v, want failed_precondition", err)
	}
	content, err = os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "newer content\n" {
		t.Fatalf("stale discard changed newer content: %q", content)
	}

	untrackedPath := "untracked.txt"
	if err := os.WriteFile(filepath.Join(root, untrackedPath), []byte("remove me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	untrackedPreview, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{RepositoryPath: ".", Path: untrackedPath})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.DiscardChanges(context.Background(), engine.DiscardGitChangesRequest{
		RepositoryPath: ".", Path: untrackedPath, ExpectedDiffSnapshotID: untrackedPreview.SnapshotID,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, untrackedPath)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("untracked file still exists after discard: %v", err)
	}
}

func TestMutationSnapshotsAreBoundToCanonicalRepository(t *testing.T) {
	workspaceRoot := t.TempDir()
	repositories := []string{"repo-a", "repo-b"}
	for _, repository := range repositories {
		root := filepath.Join(workspaceRoot, repository)
		initTestRepository(t, root)
		if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("same content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestService(t, workspaceRoot)
	statusA, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "repo-a"})
	if err != nil {
		t.Fatal(err)
	}
	statusB, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "repo-b"})
	if err != nil {
		t.Fatal(err)
	}
	if statusA.StatusSnapshotID == statusB.StatusSnapshotID || statusA.IndexSnapshotID == statusB.IndexSnapshotID {
		t.Fatal("status and index snapshot IDs must be repository-specific")
	}
	_, err = service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: "repo-b", Paths: []string{"untracked.txt"},
		ExpectedStatusSnapshotID: statusA.StatusSnapshotID,
		ExpectedIndexSnapshotID:  statusA.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("cross-repository stage error = %v, want failed_precondition", err)
	}

	diffA, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: "repo-a", Path: "untracked.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	diffB, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: "repo-b", Path: "untracked.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if diffA.SnapshotID == diffB.SnapshotID {
		t.Fatal("diff snapshot IDs must be repository-specific")
	}
	_, err = service.DiscardChanges(context.Background(), engine.DiscardGitChangesRequest{
		RepositoryPath: "repo-b", Path: "untracked.txt", ExpectedDiffSnapshotID: diffA.SnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("cross-repository discard error = %v, want failed_precondition", err)
	}
	if _, err := os.Stat(filepath.Join(workspaceRoot, "repo-b", "untracked.txt")); err != nil {
		t.Fatalf("cross-repository discard changed target file: %v", err)
	}
}

func TestCommitUsesOnlyTheExpectedStagedIndex(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "baseline.txt"), []byte("baseline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "baseline.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	for _, path := range []string{"one.txt", "two.txt"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(path+" content\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	service := newTestService(t, root)
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	firstStage, err := service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{"one.txt"}, ExpectedStatusSnapshotID: status.StatusSnapshotID, ExpectedIndexSnapshotID:  status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	secondStage, err := service.StagePaths(context.Background(), engine.MutateGitPathsRequest{
		RepositoryPath: ".", Paths: []string{"two.txt"}, ExpectedStatusSnapshotID: firstStage.Status.StatusSnapshotID, ExpectedIndexSnapshotID: firstStage.Status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.CommitChanges(context.Background(), engine.CommitGitChangesRequest{
		RepositoryPath: ".", Message: "stale commit", ExpectedIndexSnapshotID: firstStage.Status.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale commit error = %v, want failed_precondition", err)
	}

	untrackedPath := "not-staged.txt"
	if err := os.WriteFile(filepath.Join(root, untrackedPath), []byte("must not be committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitMessage := "release; $(touch should-not-exist)"
	committed, err := service.CommitChanges(context.Background(), engine.CommitGitChangesRequest{
		RepositoryPath: ".", Message: commitMessage, ExpectedIndexSnapshotID: secondStage.Status.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(committed.CommitSHA) != 40 && len(committed.CommitSHA) != 64 {
		t.Fatalf("commit SHA = %q", committed.CommitSHA)
	}
	commitSubject := runGitSetup(t, root, "log", "-1", "--format=%s")
	if commitSubject != commitMessage {
		t.Fatalf("commit subject = %q, want literal message %q", commitSubject, commitMessage)
	}
	if _, err := os.Stat(filepath.Join(root, "should-not-exist")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("commit message was treated as a shell expression: %v", err)
	}
	committedFile := runGitSetup(t, root, "show", "HEAD:one.txt")
	if committedFile != "one.txt content" {
		t.Fatalf("committed one.txt = %q", committedFile)
	}
	if _, err := runGitSetupOutput(root, "show", "HEAD:not-staged.txt"); err == nil {
		t.Fatal("unstaged file was included in commit")
	}
	file := findGitFileStatus(t, committed.Status, untrackedPath)
	if !file.Untracked {
		t.Fatalf("uncommitted file status = %#v", file)
	}
	_, err = service.CommitChanges(context.Background(), engine.CommitGitChangesRequest{
		RepositoryPath: ".", Message: "nothing staged", ExpectedIndexSnapshotID: committed.Status.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("empty-index commit error = %v, want failed_precondition", err)
	}
}

func TestResetLastCommitSoftStagesLatestCommitAndPreservesWorkingTree(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "baseline.txt"), []byte("baseline\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "baseline.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	initialSHA := runGitSetup(t, root, "rev-parse", "HEAD")

	if err := os.WriteFile(filepath.Join(root, "committed.txt"), []byte("commit me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "committed.txt")
	runGitSetup(t, root, "commit", "-qm", "latest commit to undo")

	// These changes are made after the latest commit. A soft reset must keep
	// the staged addition in the index and leave the other worktree changes
	// exactly where they were.
	if err := os.WriteFile(filepath.Join(root, "pre-staged.txt"), []byte("already staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "pre-staged.txt")
	if err := os.WriteFile(filepath.Join(root, "baseline.txt"), []byte("working tree edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "untracked.txt"), []byte("untracked data\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if before.HeadCommitSHA == "" || !before.HeadHasParent || before.HeadCommitSubject != "latest commit to undo" {
		t.Fatalf("latest commit metadata = %#v", before)
	}

	result, err := service.ResetLastCommitSoft(context.Background(), engine.ResetSoftGitCommitRequest{
		RepositoryPath:           ".",
		ExpectedHeadCommitSHA:    before.HeadCommitSHA,
		ExpectedStatusSnapshotID: before.StatusSnapshotID,
		ExpectedIndexSnapshotID:  before.IndexSnapshotID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := runGitSetup(t, root, "rev-parse", "HEAD"); got != initialSHA {
		t.Fatalf("HEAD after soft reset = %q, want parent %q", got, initialSHA)
	}
	committedFile := findGitFileStatus(t, result.Status, "committed.txt")
	if !committedFile.Staged || committedFile.Unstaged {
		t.Fatalf("latest commit content was not returned to staging: %#v", committedFile)
	}
	preStagedFile := findGitFileStatus(t, result.Status, "pre-staged.txt")
	if !preStagedFile.Staged {
		t.Fatalf("pre-existing staged content was not preserved: %#v", preStagedFile)
	}
	baselineFile := findGitFileStatus(t, result.Status, "baseline.txt")
	if !baselineFile.Unstaged || baselineFile.Staged {
		t.Fatalf("unstaged working-tree edit changed during soft reset: %#v", baselineFile)
	}
	untrackedFile := findGitFileStatus(t, result.Status, "untracked.txt")
	if !untrackedFile.Untracked {
		t.Fatalf("untracked file changed during soft reset: %#v", untrackedFile)
	}
	content, err := os.ReadFile(filepath.Join(root, "baseline.txt"))
	if err != nil || string(content) != "working tree edit\n" {
		t.Fatalf("working-tree content after soft reset = %q, err %v", content, err)
	}
}

func TestResetLastCommitSoftRejectsStaleSnapshotsAndInitialCommit(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "file.txt")
	runGitSetup(t, root, "commit", "-qm", "initial")
	service := newTestService(t, root)

	initial, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if initial.HeadHasParent {
		t.Fatalf("initial commit unexpectedly reports a parent: %#v", initial)
	}
	_, err = service.ResetLastCommitSoft(context.Background(), engine.ResetSoftGitCommitRequest{
		RepositoryPath:           ".",
		ExpectedHeadCommitSHA:    initial.HeadCommitSHA,
		ExpectedStatusSnapshotID: initial.StatusSnapshotID,
		ExpectedIndexSnapshotID:  initial.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("initial commit soft reset error = %v, want failed_precondition", err)
	}

	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "file.txt")
	runGitSetup(t, root, "commit", "-qm", "second")
	_, err = service.ResetLastCommitSoft(context.Background(), engine.ResetSoftGitCommitRequest{
		RepositoryPath:           ".",
		ExpectedHeadCommitSHA:    initial.HeadCommitSHA,
		ExpectedStatusSnapshotID: initial.StatusSnapshotID,
		ExpectedIndexSnapshotID:  initial.IndexSnapshotID,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale soft reset error = %v, want failed_precondition", err)
	}
	if got := runGitSetup(t, root, "log", "-1", "--format=%s"); got != "second" {
		t.Fatalf("stale request changed latest commit: %q", got)
	}
}

func findGitFileStatus(t *testing.T, status engine.GitStatus, path string) engine.GitFileStatus {
	t.Helper()
	for _, file := range status.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("Git status does not contain %q: %#v", path, status.Files)
	return engine.GitFileStatus{}
}

func runGitSetupOutput(root string, args ...string) (string, error) {
	command := exec.Command("git", args...)
	command.Dir = root
	command.Env = gitEnvironment()
	output, err := command.CombinedOutput()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func TestStatusParserHandlesDetachedUpstreamConflictsAndRenames(t *testing.T) {
	output := []byte(strings.Join([]string{
		"# branch.head (detached)",
		"# branch.upstream origin/main",
		"# branch.ab +2 -1",
		"? untracked file.txt",
		"1 .M N... 100644 100644 100644 abc abc modified.txt",
		"2 R. N... 100644 100644 100644 abc abc R100 renamed.txt",
		"original.txt",
		"u UU N... 100644 100644 100644 100644 abc abc abc conflicted.txt",
		"",
	}, "\x00"))
	status := parseStatus(output, false)
	if !status.Detached || status.Branch != "" || status.Upstream != "origin/main" ||
		status.Ahead != 2 || status.Behind != 1 || !status.AheadBehindKnown {
		t.Fatalf("branch metadata was not parsed: %#v", status)
	}
	files := map[string]engine.GitFileStatus{}
	for _, file := range status.Files {
		files[file.Path] = file
	}
	if !files["untracked file.txt"].Untracked ||
		!files["modified.txt"].Unstaged ||
		!files["renamed.txt"].Renamed ||
		files["renamed.txt"].OriginalPath != "original.txt" ||
		!files["conflicted.txt"].Conflicted {
		t.Fatalf("porcelain-v2 entries were not parsed: %#v", files)
	}
}

func TestRepositoryAndDiffPathsCannotEscapeWorkspaceOrRepository(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	service := newTestService(t, root)

	_, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "../"})
	if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodeInvalidArgument {
		t.Fatalf("workspace escape error = %v (%v)", err, code)
	}
	_, err = service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", Path: "../outside.txt",
	})
	if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodePermissionDenied {
		t.Fatalf("repository escape error = %v (%v)", err, code)
	}
}

func TestDiffPathCannotEscapeRepositoryThroughSymlinks(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside workspace data\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "outside-file.txt")); err != nil {
		t.Skipf("symlinks are unavailable on this host: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside-directory")); err != nil {
		t.Skipf("directory symlinks are unavailable on this host: %v", err)
	}
	service := newTestService(t, root)

	for _, path := range []string{"outside-file.txt", filepath.Join("outside-directory", "missing.txt")} {
		_, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
			RepositoryPath: ".", Path: path,
		})
		if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodePermissionDenied {
			t.Fatalf("symlink diff path %q error = %v (%v)", path, err, code)
		}
	}
}

func TestDiffRejectsExcessiveContextLines(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	service := newTestService(t, root)
	_, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", ContextLines: 21,
	})
	if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodeInvalidArgument {
		t.Fatalf("excessive context error = %v (%v)", err, code)
	}
}

func TestStatusDetectsInProgressMerge(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	service := newTestService(t, root)
	gitDirectory := filepath.Join(root, ".git")
	if err := os.WriteFile(filepath.Join(gitDirectory, "MERGE_HEAD"), []byte(strings.Repeat("a", 40)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if status.Operation != "merge" {
		t.Fatalf("operation state = %q, want merge", status.Operation)
	}
}

func TestUntrackedBinaryDiffIsMarkedAsBinary(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	binary := []byte{0, 1, 2, 3, 0, 255, 10}
	if err := os.WriteFile(filepath.Join(root, "binary.dat"), binary, 0o644); err != nil {
		t.Fatal(err)
	}
	service := newTestService(t, root)
	diff, err := service.GetDiff(context.Background(), engine.GetGitDiffRequest{
		RepositoryPath: ".", Path: "binary.dat",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !diff.Binary {
		t.Fatalf("binary diff was not marked: %#v", diff)
	}
}

func TestMissingCommitIdentityIsReportedInStatus(t *testing.T) {
	root := t.TempDir()
	runGitSetup(t, root, "init", "-q")
	// Empty repository-level values override any machine-wide Git identity.
	runGitSetup(t, root, "config", "user.name", "")
	runGitSetup(t, root, "config", "user.email", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	service := newTestService(t, root)
	status, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	if status.CommitIdentityConfigured {
		t.Fatalf("status should report missing identity: %#v", status)
	}
}

func TestRepositoryPathCannotResolveThroughWorkspaceSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	initTestRepository(t, outside)
	if err := os.Symlink(outside, filepath.Join(root, "outside-link")); err != nil {
		t.Skipf("symlinks are unavailable on this host: %v", err)
	}
	service := newTestService(t, root)
	_, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "outside-link"})
	if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodeInvalidArgument {
		t.Fatalf("symlink repository escape error = %v (%v)", err, code)
	}
}

func TestGitUnavailableIsReportedWithoutFailingConstruction(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	service := New(w)
	service.gitBinary = ""
	_, err = service.ListRepositories(context.Background(), engine.ListGitRepositoriesRequest{})
	if code, ok := engine.ErrorCodeOf(err); !ok || code != engine.CodeUnavailable {
		t.Fatalf("Git unavailable error = %v (%v)", err, code)
	}
}
