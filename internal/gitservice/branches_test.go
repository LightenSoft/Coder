package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/engine"
)

func commitGitFile(t *testing.T, root, path, value, message string) string {
	t.Helper()
	fullPath := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitSetup(t, root, "add", "--", path)
	runGitSetup(t, root, "commit", "-qm", message)
	return runGitSetup(t, root, "rev-parse", "HEAD")
}

func TestListBranchesSeparatesLocalRemoteAndSymbolicHead(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "readme.md", "base\n", "initial")
	runGitSetup(t, root, "branch", "feature/topic")
	currentBranch := runGitSetup(t, root, "branch", "--show-current")
	head := runGitSetup(t, root, "rev-parse", "HEAD")
	runGitSetup(t, root, "update-ref", "refs/remotes/origin/main", head)
	runGitSetup(t, root, "update-ref", "refs/remotes/origin/feature/topic", head)
	runGitSetup(t, root, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")

	service := newTestService(t, root)
	result, err := service.ListBranches(context.Background(), engine.ListGitBranchesRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	local := make(map[string]engine.GitBranch, len(result.LocalBranches))
	for _, branch := range result.LocalBranches {
		local[branch.Name] = branch
	}
	remote := make(map[string]engine.GitBranch, len(result.RemoteBranches))
	for _, branch := range result.RemoteBranches {
		remote[branch.Name] = branch
	}
	if current, ok := local[currentBranch]; !ok || !current.Current {
		t.Fatalf("current local branch missing or not current: %#v", result.LocalBranches)
	}
	if _, ok := local["feature/topic"]; !ok {
		t.Fatalf("nested local branch missing: %#v", result.LocalBranches)
	}
	if main, ok := remote["origin/main"]; !ok || !main.Remote {
		t.Fatalf("remote main branch missing: %#v", result.RemoteBranches)
	}
	if feature, ok := remote["origin/feature/topic"]; !ok || !feature.Remote {
		t.Fatalf("remote nested branch missing: %#v", result.RemoteBranches)
	}
	if _, ok := remote["origin/HEAD"]; ok {
		t.Fatalf("remote symbolic HEAD must not be listed as a switchable branch: %#v", result.RemoteBranches)
	}
}

func TestCreateBranchUsesReviewedHeadAndDoesNotSwitch(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "readme.md", "base\n", "initial")
	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreateBranch(context.Background(), engine.CreateGitBranchRequest{
		RepositoryPath: ".", BranchName: "feature/new-work", ExpectedHeadCommitSHA: before.HeadCommitSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Status.Branch != before.Branch || created.Status.Detached {
		t.Fatalf("creating a branch unexpectedly switched HEAD: %#v", created.Status)
	}
	list, err := service.ListBranches(context.Background(), engine.ListGitBranchesRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, branch := range list.LocalBranches {
		found = found || branch.Name == "feature/new-work"
	}
	if !found {
		t.Fatalf("created branch is missing: %#v", list.LocalBranches)
	}

	_, err = service.CreateBranch(context.Background(), engine.CreateGitBranchRequest{
		RepositoryPath: ".", BranchName: "feature/new-work", ExpectedHeadCommitSHA: before.HeadCommitSHA,
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("duplicate branch error = %v, want conflict", err)
	}
	_, err = service.CreateBranch(context.Background(), engine.CreateGitBranchRequest{
		RepositoryPath: ".", BranchName: "bad name", ExpectedHeadCommitSHA: before.HeadCommitSHA,
	})
	if !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("invalid branch error = %v, want invalid_argument", err)
	}

	commitGitFile(t, root, "next.txt", "next\n", "advance head")
	_, err = service.CreateBranch(context.Background(), engine.CreateGitBranchRequest{
		RepositoryPath: ".", BranchName: "feature/stale", ExpectedHeadCommitSHA: before.HeadCommitSHA,
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale HEAD branch creation error = %v, want failed_precondition", err)
	}
}

func TestSwitchBranchRequiresDirtyConfirmationAndNeverOverwritesChanges(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "shared.txt", "base\n", "initial")
	baseBranch := runGitSetup(t, root, "branch", "--show-current")
	runGitSetup(t, root, "branch", "target")
	runGitSetup(t, root, "switch", "target")
	commitGitFile(t, root, "shared.txt", "target version\n", "target change")
	runGitSetup(t, root, "switch", baseBranch)
	if err := os.WriteFile(filepath.Join(root, "shared.txt"), []byte("local uncommitted version\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	request := engine.SwitchGitBranchRequest{
		RepositoryPath: ".", BranchName: "target",
		ExpectedHeadCommitSHA:    before.HeadCommitSHA,
		ExpectedStatusSnapshotID: before.StatusSnapshotID,
		ExpectedIndexSnapshotID:  before.IndexSnapshotID,
	}
	_, err = service.SwitchBranch(context.Background(), request)
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("dirty switch without confirmation error = %v, want failed_precondition", err)
	}
	request.ConfirmDirty = true
	_, err = service.SwitchBranch(context.Background(), request)
	if err == nil {
		t.Fatal("switch that would overwrite dirty worktree should be rejected by Git")
	}
	if got := runGitSetup(t, root, "branch", "--show-current"); got != baseBranch {
		t.Fatalf("branch after rejected switch = %q, want %q", got, baseBranch)
	}
	value, readErr := os.ReadFile(filepath.Join(root, "shared.txt"))
	if readErr != nil || string(value) != "local uncommitted version\n" {
		t.Fatalf("local worktree content after rejected switch = %q, err %v", value, readErr)
	}
}

func TestSwitchBranchRejectsStaleSnapshotsAndSwitchesCleanWorktree(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "base.txt", "base\n", "initial")
	runGitSetup(t, root, "branch", "feature/clean")
	service := newTestService(t, root)
	before, err := service.GetStatus(context.Background(), engine.GetGitStatusRequest{RepositoryPath: "."})
	if err != nil {
		t.Fatal(err)
	}
	request := engine.SwitchGitBranchRequest{
		RepositoryPath: ".", BranchName: "feature/clean",
		ExpectedHeadCommitSHA:    before.HeadCommitSHA,
		ExpectedStatusSnapshotID: before.StatusSnapshotID,
		ExpectedIndexSnapshotID:  before.IndexSnapshotID,
	}
	switched, err := service.SwitchBranch(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if switched.Status.Branch != "feature/clean" {
		t.Fatalf("current branch = %q, want feature/clean", switched.Status.Branch)
	}
	_, err = service.SwitchBranch(context.Background(), request)
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale switch error = %v, want failed_precondition", err)
	}
}

func TestListHistoryPaginatesAgainstPinnedHeadAndIncludesChangedFiles(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "one.txt", "one\n", "first")
	commitGitFile(t, root, "two.txt", "two\n", "second")
	commitGitFile(t, root, "three.txt", "three\n", "third")
	service := newTestService(t, root)

	first, err := service.ListHistory(context.Background(), engine.ListGitHistoryRequest{
		RepositoryPath: ".", Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Commits) != 2 || !first.HasMore || first.NextCursor == "" {
		t.Fatalf("first history page = %#v", first)
	}
	if first.Commits[0].Subject != "third" || first.Commits[1].Subject != "second" {
		t.Fatalf("history order = %#v", first.Commits)
	}
	if first.Commits[0].ChangedFiles != 1 || len(first.Commits[0].Files) != 1 ||
		first.Commits[0].Files[0] != "three.txt" {
		t.Fatalf("changed-file summary = %#v", first.Commits[0])
	}

	commitGitFile(t, root, "four.txt", "four\n", "fourth after page one")
	second, err := service.ListHistory(context.Background(), engine.ListGitHistoryRequest{
		RepositoryPath: ".", Limit: 2, Cursor: first.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Commits) != 1 || second.HasMore || second.Commits[0].Subject != "first" {
		t.Fatalf("second page should remain pinned to the original HEAD: %#v", second)
	}
	if strings.Contains(second.Commits[0].Subject, "fourth") {
		t.Fatalf("new commits leaked into pinned history: %#v", second.Commits)
	}
}

func TestListHistoryRejectsInvalidCursorAndPageSize(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	commitGitFile(t, root, "one.txt", "one\n", "first")
	service := newTestService(t, root)

	_, err := service.ListHistory(context.Background(), engine.ListGitHistoryRequest{
		RepositoryPath: ".", Limit: 51,
	})
	if !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("excessive page size error = %v, want invalid_argument", err)
	}
	_, err = service.ListHistory(context.Background(), engine.ListGitHistoryRequest{
		RepositoryPath: ".", Cursor: "not-a-cursor",
	})
	if !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("invalid cursor error = %v, want invalid_argument", err)
	}
}

func TestGitHistoryCursorIsBoundToRepositoryPath(t *testing.T) {
	root := t.TempDir()
	initTestRepository(t, root)
	head := commitGitFile(t, root, "one.txt", "one\n", "first")
	if _, _, err := decodeGitHistoryCursor(encodeGitHistoryCursor(".", head, 0), "nested"); err == nil {
		t.Fatal("history cursor must not be reusable for another repository")
	}
}
