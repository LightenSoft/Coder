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
	Path          string `json:"path"`
	OriginalPath  string `json:"original_path,omitempty"`
	IndexStatus   string `json:"index_status"`
	WorktreeStatus string `json:"worktree_status"`
	Staged        bool   `json:"staged"`
	Unstaged      bool   `json:"unstaged"`
	Untracked     bool   `json:"untracked,omitempty"`
	Conflicted    bool   `json:"conflicted,omitempty"`
	Renamed       bool   `json:"renamed,omitempty"`
	Deleted       bool   `json:"deleted,omitempty"`
}

// GitStatus is a bounded, read-only snapshot of one repository.
type GitStatus struct {
	RepositoryPath             string          `json:"repository_path"`
	Branch                     string          `json:"branch,omitempty"`
	Detached                   bool            `json:"detached,omitempty"`
	Upstream                   string          `json:"upstream,omitempty"`
	Ahead                      int             `json:"ahead,omitempty"`
	Behind                     int             `json:"behind,omitempty"`
	AheadBehindKnown           bool            `json:"ahead_behind_known,omitempty"`
	Clean                      bool            `json:"clean"`
	Files                      []GitFileStatus `json:"files"`
	FilesTruncated             bool            `json:"files_truncated,omitempty"`
	Operation                  string          `json:"operation,omitempty"`
	CommitIdentityConfigured   bool            `json:"commit_identity_configured"`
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
// when Content has been truncated. Binary diffs are indicated explicitly.
type GitDiff struct {
	RepositoryPath string `json:"repository_path"`
	Path           string `json:"path,omitempty"`
	Staged         bool   `json:"staged"`
	Content        string `json:"content"`
	Bytes          int64  `json:"bytes"`
	Truncated      bool   `json:"truncated,omitempty"`
	Binary         bool   `json:"binary,omitempty"`
}
