package engine

// ListGitRepositoriesRequest lists Git repositories discovered under the
// engine's canonical workspace root.
type ListGitRepositoriesRequest struct{}

// GitRepository is a workspace-relative repository reference. Path is "."
// when the repository is the workspace root.
type GitRepository struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	IsWorktree bool   `json:"is_worktree,omitempty"`
}

// ListGitRepositoriesResult is a bounded repository-discovery snapshot.
type ListGitRepositoriesResult struct {
	Repositories []GitRepository `json:"repositories"`
	Truncated    bool            `json:"truncated,omitempty"`
	Warnings     []string        `json:"warnings,omitempty"`
}

// GetGitStatusRequest identifies a workspace-relative repository root.
type GetGitStatusRequest struct {
	RepositoryPath string `json:"repository_path"`
}

// GitFileStatus describes one path from porcelain-v2 status output.
type GitFileStatus struct {
	Path           string `json:"path"`
	OriginalPath   string `json:"original_path,omitempty"`
	IndexStatus    string `json:"index_status"`
	WorktreeStatus string `json:"worktree_status"`
	Staged         bool   `json:"staged"`
	Unstaged       bool   `json:"unstaged"`
	Untracked      bool   `json:"untracked,omitempty"`
	Conflicted     bool   `json:"conflicted,omitempty"`
	Renamed        bool   `json:"renamed,omitempty"`
	Deleted        bool   `json:"deleted,omitempty"`
}

// GitStatus is a bounded snapshot. Snapshot IDs bind later mutations to the
// exact status/index state the UI showed when the user selected an action.
type GitStatus struct {
	RepositoryPath           string          `json:"repository_path"`
	Branch                   string          `json:"branch,omitempty"`
	Detached                 bool            `json:"detached,omitempty"`
	Upstream                 string          `json:"upstream,omitempty"`
	Ahead                    int             `json:"ahead,omitempty"`
	Behind                   int             `json:"behind,omitempty"`
	AheadBehindKnown         bool            `json:"ahead_behind_known,omitempty"`
	Clean                    bool            `json:"clean"`
	Files                    []GitFileStatus `json:"files"`
	FilesTruncated           bool            `json:"files_truncated,omitempty"`
	Operation                string          `json:"operation,omitempty"`
	CommitIdentityConfigured bool            `json:"commit_identity_configured"`
	StatusSnapshotID         string          `json:"status_snapshot_id,omitempty"`
	IndexSnapshotID          string          `json:"index_snapshot_id,omitempty"`
}

// GetGitDiffRequest retrieves a bounded staged or unstaged diff. Path is
// optional; when supplied it must be relative to the selected repository.
type GetGitDiffRequest struct {
	RepositoryPath string `json:"repository_path"`
	Path           string `json:"path,omitempty"`
	Staged         bool   `json:"staged,omitempty"`
	ContextLines   int    `json:"context_lines,omitempty"`
}

// GitDiff is a bounded diff snapshot. Bytes reports the full output size even
// when Content has been truncated. SnapshotID fingerprints the complete diff
// and selected working-tree file, not just the displayed preview.
type GitDiff struct {
	RepositoryPath string `json:"repository_path"`
	Path           string `json:"path,omitempty"`
	Staged         bool   `json:"staged"`
	Content        string `json:"content"`
	Bytes          int64  `json:"bytes"`
	Truncated      bool   `json:"truncated,omitempty"`
	Binary         bool   `json:"binary,omitempty"`
	SnapshotID     string `json:"snapshot_id"`
}

// MutateGitPathsRequest stages or unstages a set of exact repository-relative
// paths. ExpectedStatusSnapshotID prevents stale UI selections from being
// applied after the working-tree status has changed.
type MutateGitPathsRequest struct {
	RepositoryPath            string   `json:"repository_path"`
	Paths                     []string `json:"paths"`
	ExpectedStatusSnapshotID  string   `json:"expected_status_snapshot_id"`
	ExpectedIndexSnapshotID   string   `json:"expected_index_snapshot_id"`
}

// GitMutationResult returns the authoritative status after a Git mutation.
type GitMutationResult struct {
	RepositoryPath string    `json:"repository_path"`
	Status         GitStatus `json:"status"`
}

// DiscardGitChangesRequest discards only the working-tree changes for one
// selected path. The expected diff snapshot must match immediately before the
// destructive operation.
type DiscardGitChangesRequest struct {
	RepositoryPath          string `json:"repository_path"`
	Path                    string `json:"path"`
	ExpectedDiffSnapshotID  string `json:"expected_diff_snapshot_id"`
}

// CommitGitChangesRequest creates a commit from the current index only.
type CommitGitChangesRequest struct {
	RepositoryPath            string `json:"repository_path"`
	Message                   string `json:"message"`
	ExpectedIndexSnapshotID   string `json:"expected_index_snapshot_id"`
}

// GitCommitResult identifies the new commit and includes the refreshed status.
type GitCommitResult struct {
	RepositoryPath string    `json:"repository_path"`
	CommitSHA      string    `json:"commit_sha"`
	Status         GitStatus `json:"status"`
}
