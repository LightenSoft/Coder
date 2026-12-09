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

// GitStatus is a bounded snapshot. StatusSnapshotID fingerprints porcelain
// state; IndexSnapshotID fingerprints the staged index entries. Mutations require
// both tokens so stale UI state cannot act on a changed status or index.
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
	HeadCommitSHA            string          `json:"head_commit_sha,omitempty"`
	HeadCommitSubject        string          `json:"head_commit_subject,omitempty"`
	HeadHasParent            bool            `json:"head_has_parent,omitempty"`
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
// and, when safely available, the selected working-tree file. It is empty when
// a complete working-tree fingerprint is not safe or practical.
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
// paths. Both expected snapshot IDs prevent stale selections from being applied
// after either working-tree status or staged index contents have changed.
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

// ResetSoftGitCommitRequest moves the current branch back one commit with
// --soft, preserving the index and working tree. Snapshot values guard against
// applying the operation to a repository state different from the one reviewed.
type ResetSoftGitCommitRequest struct {
	RepositoryPath            string `json:"repository_path"`
	ExpectedHeadCommitSHA     string `json:"expected_head_commit_sha"`
	ExpectedStatusSnapshotID  string `json:"expected_status_snapshot_id"`
	ExpectedIndexSnapshotID   string `json:"expected_index_snapshot_id"`
}

// GitCommitResult identifies the new commit and includes the refreshed status.
type GitCommitResult struct {
	RepositoryPath string    `json:"repository_path"`
	CommitSHA      string    `json:"commit_sha"`
	Status         GitStatus `json:"status"`
}
