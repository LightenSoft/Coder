package tools

type emptyInput struct{}

type listFilesInput struct {
	Path       string `json:"path,omitempty" description:"Subdirectory relative to the workspace root. Defaults to the root."`
	MaxEntries int    `json:"max_entries,omitempty" description:"Maximum number of paths to return (1-500). Defaults to 200."`
}

type listFilesOutput struct {
	Files     []string `json:"files"`
	Truncated bool     `json:"truncated"`
}

type searchFilesInput struct {
	Query      string `json:"query" description:"Case-insensitive literal text to search for."`
	Path       string `json:"path,omitempty" description:"Optional subdirectory to search."`
	MaxResults int    `json:"max_results,omitempty" description:"Maximum matching lines to return (1-200). Defaults to 80."`
}

type searchFilesOutput struct {
	Matches   []string `json:"matches"`
	Truncated bool     `json:"truncated"`
}

type readFileInput struct {
	Path   string `json:"path" description:"File path relative to the workspace root."`
	Offset int    `json:"offset,omitempty" description:"1-based starting line number. Defaults to 1. Use to reread a specific current section of the file."`
	Limit  int    `json:"limit,omitempty" description:"Maximum number of lines to return from offset. Omit or set to 0 to read until the configured output-byte limit."`
}

type readFileOutput struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
}

type gitStatusInput struct {
	RepositoryPath string `json:"repository_path,omitempty" description:"Repository path relative to the workspace. Defaults to the workspace root."`
}

type gitDiffInput struct {
	RepositoryPath string `json:"repository_path,omitempty" description:"Repository path relative to the workspace. Defaults to the workspace root."`
	Staged         bool   `json:"staged,omitempty" description:"When true, show the staged diff."`
	Path           string `json:"path,omitempty" description:"Optional file path relative to the selected repository."`
}

type commandOutput struct {
	Output       string `json:"output"`
	Succeeded    bool   `json:"succeeded"`
	ExitCode     *int   `json:"exit_code,omitempty"`
	Error        string `json:"error,omitempty"`
	Truncated    bool   `json:"truncated,omitempty"`
	SafetyLevel  string `json:"safety_level,omitempty"`
	SafetyReason string `json:"safety_reason,omitempty"`
	Approval     string `json:"approval,omitempty"`
	Blocked      bool   `json:"blocked,omitempty"`
}

type runCommandInput struct {
	Command        string `json:"command" description:"Bash command to execute in the workspace."`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" description:"Optional execution timeout in seconds. Omit or set to 0 to allow the command to run until it finishes or is cancelled."`
}

type terminalHandoffInput struct {
	Command          string `json:"command" description:"The exact single-line command proposed for user review; it will not be executed by this tool."`
	WorkingDirectory string `json:"working_directory,omitempty" description:"Existing directory inside the workspace. Defaults to the workspace root."`
}

type terminalHandoffOutput struct {
	ProposalID       string `json:"proposal_id"`
	WorkingDirectory string `json:"working_directory"`
	Message          string `json:"message"`
}

type writeFileInput struct {
	Path    string `json:"path" description:"File path relative to the workspace root."`
	Content string `json:"content" description:"Complete file content to write."`
}

type editFileInput struct {
	Path       string `json:"path" description:"File path relative to the workspace root."`
	OldText    string `json:"old_text" description:"Exact text that must exist in the file."`
	NewText    string `json:"new_text" description:"Replacement text."`
	ReplaceAll bool   `json:"replace_all,omitempty" description:"Replace every occurrence instead of the first."`
}

type moveFileInput struct {
	Source      string `json:"source" description:"Existing regular file path relative to the workspace root."`
	Destination string `json:"destination" description:"New file path relative to the workspace root. The destination must not already exist."`
}

type applyPatchInput struct {
	Patch string `json:"patch" description:"Unified Git diff to apply. Paths must remain within the workspace."`
}

type sshExecInput struct {
	Host           string `json:"host" description:"SSH config alias or user@hostname."`
	Command        string `json:"command" description:"Remote command to execute."`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" description:"Optional execution timeout in seconds. Omit or set to 0 to allow the command to run until it finishes or is cancelled."`
}

type fileOutput struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

type webSearchInput struct {
	Query      string `json:"query" description:"Search the public web for current information. Keep the query concise and specific (maximum 400 characters)."`
	Topic      string `json:"topic,omitempty" description:"Search topic: general, news, or finance. Defaults to general." enum:"general,news,finance"`
	TimeRange  string `json:"time_range,omitempty" description:"Optional freshness filter: day, week, month, or year." enum:"day,week,month,year"`
	MaxResults int    `json:"max_results,omitempty" description:"Maximum results to return, up to the configured Coder limit (1-10)."`
}

type webFetchInput struct {
	URL   string `json:"url" description:"Public HTTPS URL of a webpage to retrieve as Markdown. Local, private, non-HTTPS and credential-bearing URLs are rejected."`
	Query string `json:"query,omitempty" description:"Optional focus query used to prioritize relevant page content."`
}
