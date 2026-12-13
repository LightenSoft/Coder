package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/commandsafety"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/executil"
	"github.com/ubpat16/coder/internal/gitservice"
	"github.com/ubpat16/coder/internal/session"
	sshclient "github.com/ubpat16/coder/internal/ssh"
	"github.com/ubpat16/coder/internal/websearch"
	"github.com/ubpat16/coder/internal/workspace"
)

type Registry struct {
	workspace                   *workspace.Workspace
	gitService                  *gitservice.Service
	limits                      config.LimitsConfig
	ssh                         sshclient.Client
	approval                    *approval.Broker
	activity                    *activityevents.Broker
	webConfig                   config.WebConfig
	web                         websearch.Provider
	plans                       *session.Store
	autoApproveFileMutations    bool
	approvalPolicy              string
	autoApproveSafeCommands     bool
	autoApproveCommandAllowlist []string
	autoApproveCommandProfiles  []string
	semaphore                   chan struct{}
}

func NewRegistry(w *workspace.Workspace, cfg config.Config, broker *approval.Broker, plans *session.Store, activityBrokers ...*activityevents.Broker) *Registry {
	return NewRegistryWithGitService(w, cfg, broker, plans, nil, activityBrokers...)
}

// NewRegistryWithGitService wires Agent tools to the same read-only Git
// service used by the host RPC layer.
func NewRegistryWithGitService(w *workspace.Workspace, cfg config.Config, broker *approval.Broker, plans *session.Store, git *gitservice.Service, activityBrokers ...*activityevents.Broker) *Registry {
	if git == nil {
		git = gitservice.New(w)
	}
	var workspaceRoot string
	if w != nil {
		workspaceRoot = w.Root
	}
	profiles := commandsafety.ResolveProfiles(
		workspaceRoot, cfg.Workspace.AutoApproveCommandProfiles, cfg.Workspace.AutoDetectCommandProfiles,
	)
	var activityBroker *activityevents.Broker
	if len(activityBrokers) > 0 {
		activityBroker = activityBrokers[0]
	}
	return &Registry{
		workspace: w, gitService: git, limits: cfg.Limits, webConfig: cfg.Web, plans: plans,
		autoApproveFileMutations:    cfg.Workspace.AutoApproveFileMutations,
		approvalPolicy:              cfg.Workspace.EffectiveApprovalPolicy(),
		autoApproveSafeCommands:     cfg.Workspace.AutoApproveSafeCommands,
		autoApproveCommandAllowlist: append([]string(nil), cfg.Workspace.AutoApproveCommandAllowlist...),
		autoApproveCommandProfiles:  append([]string(nil), profiles...),
		ssh:                         sshclient.Client{Binary: cfg.SSH.Binary}, approval: broker, activity: activityBroker,
		semaphore: make(chan struct{}, max(1, cfg.Limits.MaxConcurrentTools)),
	}
}

func (r *Registry) Register(agent *agentic.Agent, sshEnabled bool) error {
	if err := r.addReadTools(agent); err != nil {
		return err
	}
	if err := r.addPlanTools(agent); err != nil {
		return err
	}
	if r.webConfig.Enabled {
		apiKey := strings.TrimSpace(os.Getenv(r.webConfig.APIKeyEnv))
		if apiKey == "" {
			return fmt.Errorf("web search is enabled but environment variable %s is empty", r.webConfig.APIKeyEnv)
		}
		provider, err := websearch.NewTavily(apiKey, time.Duration(r.webConfig.RequestTimeoutSeconds)*time.Second, r.webConfig.MaxContentBytes)
		if err != nil {
			return fmt.Errorf("configure web search provider: %w", err)
		}
		r.web = provider
		if err := r.addWebTools(agent); err != nil {
			return err
		}
	}
	if err := r.addApprovalTools(agent, sshEnabled); err != nil {
		return err
	}
	return nil
}

func (r *Registry) addReadTools(agent *agentic.Agent) error {
	if err := addAuto(agent, "list_files", "List files and directories inside the current workspace. Excludes common generated and dependency directories.", func(ctx context.Context, in listFilesInput) (listFilesOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return listFilesOutput{}, err
		}
		defer r.release()
		return r.listFiles(in)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "search_files", "Search text inside workspace files. Returns matching paths and line numbers; ignores binary and generated files.", func(ctx context.Context, in searchFilesInput) (searchFilesOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return searchFilesOutput{}, err
		}
		defer r.release()
		return r.searchFiles(ctx, in)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "read_file", "Read the current contents of a UTF-8 text file within the workspace. Use offset (1-based line number) and limit (line count) to inspect or reread a specific section. Files are read from disk on every call; previous reads are not cached. Large results are truncated at the configured output-byte limit.", func(ctx context.Context, in readFileInput) (readFileOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return readFileOutput{}, err
		}
		defer r.release()
		return r.readFile(in)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "git_repositories", "List Git repositories and worktrees inside the current workspace. Read-only.", func(ctx context.Context, _ emptyInput) (engine.ListGitRepositoriesResult, error) {
		if err := r.acquire(ctx); err != nil {
			return engine.ListGitRepositoriesResult{}, err
		}
		defer r.release()
		return r.gitService.ListRepositories(ctx, engine.ListGitRepositoriesRequest{})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "git_status", "Show branch, upstream, staged, unstaged, untracked and conflicted-file state for a workspace repository. repository_path is relative to the workspace; use \".\" for the root repository. Read-only.", func(ctx context.Context, in gitStatusInput) (engine.GitStatus, error) {
		if err := r.acquire(ctx); err != nil {
			return engine.GitStatus{}, err
		}
		defer r.release()
		return r.gitService.GetStatus(ctx, engine.GetGitStatusRequest{RepositoryPath: in.RepositoryPath})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "git_diff", "Show a bounded staged or unstaged diff for one workspace repository. repository_path is relative to the workspace; path is relative to the repository. Both values must remain inside the workspace. Read-only.", func(ctx context.Context, in gitDiffInput) (engine.GitDiff, error) {
		if err := r.acquire(ctx); err != nil {
			return engine.GitDiff{}, err
		}
		defer r.release()
		return r.gitService.GetDiff(ctx, engine.GetGitDiffRequest{
			RepositoryPath: in.RepositoryPath,
			Path:           in.Path,
			Staged:         in.Staged,
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "suggest_terminal_handoff", "Propose one command for the user to review and optionally place into an interactive terminal. This tool never executes commands or accesses a PTY. command must be a single line. working_directory must be an existing directory inside the active workspace.", func(ctx context.Context, in terminalHandoffInput) (terminalHandoffOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return terminalHandoffOutput{}, err
		}
		defer r.release()
		return r.suggestTerminalHandoff(ctx, in)
	}); err != nil {
		return err
	}
	return nil
}

func (r *Registry) addApprovalTools(agent *agentic.Agent, sshEnabled bool) error {
	if err := r.addSafetyAssessedCommand(agent); err != nil {
		return err
	}
	if err := addFileMutation(agent, r.approval, r.autoApproveFileMutations, "write_file", "Create or replace a file inside the workspace. Uses automatic approval only when workspace.auto_approve_file_mutations is enabled; otherwise requires user approval.", func(ctx context.Context, in writeFileInput) (fileOutput, error) {
		if err := r.requireApprovedPlan(ctx); err != nil {
			return fileOutput{}, err
		}
		if err := r.acquire(ctx); err != nil {
			return fileOutput{}, err
		}
		defer r.release()
		return r.writeFile(in)
	}); err != nil {
		return err
	}
	if err := addFileMutation(agent, r.approval, r.autoApproveFileMutations, "edit_file", "Replace an exact text fragment in a workspace file. Uses automatic approval only when workspace.auto_approve_file_mutations is enabled; otherwise requires user approval.", func(ctx context.Context, in editFileInput) (fileOutput, error) {
		if err := r.requireApprovedPlan(ctx); err != nil {
			return fileOutput{}, err
		}
		if err := r.acquire(ctx); err != nil {
			return fileOutput{}, err
		}
		defer r.release()
		return r.editFile(in)
	}); err != nil {
		return err
	}
	if err := addFileMutation(agent, r.approval, r.autoApproveFileMutations, "apply_patch", "Apply a unified Git patch to files inside the workspace. Uses automatic approval only when workspace.auto_approve_file_mutations is enabled; otherwise requires user approval.", func(ctx context.Context, in applyPatchInput) (commandOutput, error) {
		if err := r.requireApprovedPlan(ctx); err != nil {
			return commandOutput{}, err
		}
		if err := r.acquire(ctx); err != nil {
			return commandOutput{}, err
		}
		defer r.release()
		return r.applyPatch(ctx, in)
	}); err != nil {
		return err
	}
	if err := addFileMutation(agent, r.approval, r.autoApproveFileMutations, "move_file", "Move or rename a regular file to another path inside the workspace. The destination must not already exist, and its parent directory must exist. Uses automatic approval only when workspace.auto_approve_file_mutations is enabled; otherwise requires user approval.", func(ctx context.Context, in moveFileInput) (fileOutput, error) {
		if err := r.requireApprovedPlan(ctx); err != nil {
			return fileOutput{}, err
		}
		if err := r.acquire(ctx); err != nil {
			return fileOutput{}, err
		}
		defer r.release()
		return r.moveFile(in)
	}); err != nil {
		return err
	}
	if sshEnabled {
		if err := addApproval(agent, r.approval, "ssh_exec", "Execute a remote command using the system OpenSSH client and the user's SSH configuration. No execution time limit is applied by default; set timeout_seconds only when a bounded run is desired. Requires user approval.", func(ctx context.Context, in sshExecInput) (commandOutput, error) {
			if err := r.requireApprovedPlan(ctx); err != nil {
				return commandOutput{}, err
			}
			if err := r.acquire(ctx); err != nil {
				return commandOutput{}, err
			}
			defer r.release()
			return r.sshExec(ctx, in)
		}); err != nil {
			return err
		}
	}
	return nil
}

// addSafetyAssessedCommand applies the configured strict, balanced, or trusted
// profile to the Bash evaluator's syntax assessment. High-risk commands are
// blocked before they can reach the shell under every profile.
func (r *Registry) addSafetyAssessedCommand(agent *agentic.Agent) error {
	const name = "run_command"
	description := "Execute a Bash command in the workspace. Approval behavior follows workspace.approval_policy: strict requires approval for every non-blocked command; balanced auto-approves recognized low-risk read-only commands (including workspace-scoped grep/find/ls and non-writing gofmt forms) and exact allowlist entries; trusted auto-approves simple literal workspace commands, including builds and tests, while shell interpreters, network, package-management, remote, and infrastructure commands still require approval. Clearly destructive or privilege-escalating commands are blocked under every policy. Exact command allowlist entries apply only in balanced and trusted modes. Commands run with the current user's operating-system permissions."
	tool, handler, err := agentic.ToolWithContext[runCommandInput, commandOutput](name, description, r.executeAssessedCommand)
	if err != nil {
		return fmt.Errorf("register tool %s: %w", name, err)
	}
	agent.AddTool(tool, withToolBudget(handler))
	return nil
}

func (r *Registry) executeAssessedCommand(ctx context.Context, in runCommandInput) (commandOutput, error) {
	if err := r.requireApprovedPlan(ctx); err != nil {
		return commandOutput{}, err
	}

	assessment := commandsafety.EvaluateWithProfiles(in.Command, r.autoApproveCommandAllowlist, r.autoApproveCommandProfiles)
	if assessment.Level == commandsafety.High {
		return commandOutput{
			Output:       "Command blocked by Coder's local safety policy. " + assessment.Reason + " Use workspace-scoped file tools for supported file changes, or choose a safer operation.",
			SafetyLevel:  string(assessment.Level),
			SafetyReason: assessment.Reason,
			Approval:     "blocked",
			Blocked:      true,
		}, nil
	}

	approvalMode := "automatic"
	if !commandsafety.ShouldAutoApprove(r.approvalPolicy, assessment, r.autoApproveSafeCommands) {
		if r.approval == nil {
			return commandOutput{}, errors.New("command requires approval but the approval broker is unavailable")
		}
		input := map[string]any{"command": in.Command}
		if in.TimeoutSeconds > 0 {
			input["timeout_seconds"] = in.TimeoutSeconds
		}
		call := agentic.ToolUse{Name: "run_command", Input: input}
		approved, approvalErr := r.approval.AskWithRisk(ctx, call, string(assessment.Level), assessment.Reason)
		if approvalErr != nil {
			return commandOutput{}, approvalErr
		}
		if !approved {
			return commandOutput{}, errors.New("command execution was rejected by the user")
		}
		approvalMode = "user"
	}

	if err := r.acquire(ctx); err != nil {
		return commandOutput{}, err
	}
	defer r.release()
	result, runErr := r.runCommand(ctx, in)
	result.SafetyLevel = string(assessment.Level)
	result.SafetyReason = assessment.Reason
	result.Approval = approvalMode
	return result, runErr
}

func addAuto[I, O any](a *agentic.Agent, name, description string, fn func(context.Context, I) (O, error)) error {
	tool, registeredHandler, err := agentic.ToolWithContext[I, O](name, description, fn)
	if err != nil {
		return fmt.Errorf("register tool %s: %w", name, err)
	}
	a.AddTool(tool, withToolBudget(registeredHandler))
	return nil
}

func addApproval[I, O any](a *agentic.Agent, broker *approval.Broker, name, description string, fn func(context.Context, I) (O, error)) error {
	tool, handler, err := agentic.ApprovalTool[I, O](name, description, fn, func(ctx context.Context, call agentic.ToolUse) (bool, error) {
		return broker.Ask(ctx, call)
	})
	if err != nil {
		return fmt.Errorf("register approval tool %s: %w", name, err)
	}
	a.AddTool(tool, withToolBudget(handler))
	return nil
}

// addFileMutation keeps the normal per-operation approval gate unless the user
// explicitly grants the narrower workspace permission for built-in file tools.
// SSH commands continue to use addApproval; local Bash commands use the
// deterministic command-safety evaluator.
func addFileMutation[I, O any](a *agentic.Agent, broker *approval.Broker, autoApprove bool, name, description string, fn func(context.Context, I) (O, error)) error {
	if autoApprove {
		return addAuto(a, name, description, fn)
	}
	return addApproval(a, broker, name, description, fn)
}

// requireApprovedPlan prevents workspace-changing operations while the
// recommendation or final-plan approval stages are in progress. Read-only
// exploration tools remain available during planning.
func (r *Registry) requireApprovedPlan(ctx context.Context) error {
	if r.plans == nil {
		return nil
	}
	id, ok := session.IDFromContext(ctx)
	if !ok {
		return nil
	}
	workflow, err := r.plans.LoadPlanningWorkflow(id)
	if errors.Is(err, session.ErrPlanningNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check planning approval before workspace mutation: %w", err)
	}
	if workflow.Stage != session.PlanningExecution && workflow.Stage != session.PlanningCompleted && workflow.Stage != session.PlanningCancelled {
		return fmt.Errorf("workspace-changing tools are unavailable during planning stage %s; wait until the user approves the final implementation plan", workflow.Stage)
	}
	if workflow.Stage == session.PlanningExecution {
		plan, planErr := r.plans.LoadPlan(id)
		if planErr != nil {
			return fmt.Errorf("check active implementation plan before workspace mutation: %w", planErr)
		}
		if plan.Status == session.PlanPaused {
			return fmt.Errorf("workspace-changing tools are unavailable while the implementation plan is paused; wait for the user to resume it")
		}
	}
	return nil
}

func (r *Registry) acquire(ctx context.Context) error {
	select {
	case r.semaphore <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *Registry) release() { <-r.semaphore }

func (r *Registry) runCommand(ctx context.Context, in runCommandInput) (commandOutput, error) {
	if in.Command == "" {
		return commandOutput{}, fmt.Errorf("command is required")
	}
	commandCtx, cancel, err := optionalTimeoutContext(ctx, in.TimeoutSeconds)
	if err != nil {
		return commandOutput{}, err
	}
	defer cancel()

	cmd := exec.CommandContext(commandCtx, "/bin/bash", "-lc", in.Command)
	cmd.Dir = r.workspace.Root
	return r.runStreamingProcess(ctx, cmd)
}

func (r *Registry) sshExec(ctx context.Context, in sshExecInput) (commandOutput, error) {
	commandCtx, cancel, err := optionalTimeoutContext(ctx, in.TimeoutSeconds)
	if err != nil {
		return commandOutput{}, err
	}
	defer cancel()

	result, err := r.ssh.ExecStreaming(commandCtx, in.Host, in.Command, r.limits.MaxOutputBytes, func(output []byte) {
		r.publishCommandOutput(ctx, output)
	})
	if result.Truncated {
		r.publishCommandOutput(ctx, []byte("\n[output truncated by Coder]\n"))
	}
	r.publishCommandFinished(ctx, result.Output, err)
	return commandOutcome(result, err, "ssh command")
}

func (r *Registry) runStreamingProcess(ctx context.Context, cmd *exec.Cmd) (commandOutput, error) {
	result, err := executil.RunStreaming(cmd, r.limits.MaxOutputBytes, func(output []byte) {
		r.publishCommandOutput(ctx, output)
	})
	if result.Truncated {
		r.publishCommandOutput(ctx, []byte("\n[output truncated by Coder]\n"))
	}
	r.publishCommandFinished(ctx, result.Output, err)
	return commandOutcome(result, err, cmd.Path)
}

// commandOutcome preserves output from every process that successfully started.
// Agentic treats a non-nil handler error as the entire tool result, discarding
// the handler's returned value. Therefore non-zero process exits must be encoded
// in commandOutput; only failures to start the process remain Go tool errors.
func commandOutcome(result executil.Result, processErr error, operation string) (commandOutput, error) {
	out := commandOutput{
		Output:    result.Output,
		Succeeded: processErr == nil,
		Truncated: result.Truncated,
	}
	if result.ExitCodeKnown {
		exitCode := result.ExitCode
		out.ExitCode = &exitCode
	}
	if processErr == nil {
		return out, nil
	}
	out.Error = processErr.Error()
	if result.Started {
		return out, nil
	}
	if operation != "" {
		return commandOutput{}, fmt.Errorf("%s: %w", operation, processErr)
	}
	return commandOutput{}, processErr
}

func (r *Registry) publishCommandOutput(ctx context.Context, output []byte) {
	if r.activity == nil || len(output) == 0 {
		return
	}
	// Agentic installs the active tool-call metadata on the handler context.
	// Prefer that public metadata because it remains available even when an
	// instrumentation wrapper's derived context value is not propagated.
	callID := ""
	if call, ok := agentic.CurrentToolCall(ctx); ok {
		callID = call.ID
	}
	if callID == "" {
		callID = activityevents.CallIDFromContext(ctx)
	}
	if callID == "" {
		return
	}
	sessionID, _ := session.IDFromContext(ctx)
	r.activity.Publish(ctx, activityevents.Event{
		Type: activityevents.EventOutput, SessionID: sessionID, CallID: callID, Output: string(output), At: time.Now(),
	})
}

// publishCommandFinished reports process completion independently of the
// Agentic tool-lifecycle span. The execution viewer uses this event to leave
// its running state even if a generic telemetry event is delayed or dropped.
func (r *Registry) publishCommandFinished(ctx context.Context, output string, err error) {
	if r.activity == nil {
		return
	}
	callID := activityevents.CallIDFromContext(ctx)
	name := ""
	if call, ok := agentic.CurrentToolCall(ctx); ok {
		if callID == "" {
			callID = call.ID
		}
		name = call.Name
	}
	if callID == "" {
		return
	}
	sessionID, _ := session.IDFromContext(ctx)
	event := activityevents.Event{
		Type: activityevents.EventExecutionFinished, SessionID: sessionID, CallID: callID, Name: name,
		Output: output, Succeeded: err == nil, At: time.Now(),
	}
	if err != nil {
		event.Error = activityevents.FormatText(err.Error())
	}
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	r.activity.Publish(ctx, event)
}

// optionalTimeoutContext adds a deadline only when a tool call explicitly asks
// for one. The parent context remains authoritative for user interrupts and
// application shutdown when no per-call timeout is supplied.
func optionalTimeoutContext(parent context.Context, timeoutSeconds int) (context.Context, context.CancelFunc, error) {
	if timeoutSeconds < 0 {
		return nil, nil, fmt.Errorf("timeout_seconds must be zero or greater")
	}
	if timeoutSeconds == 0 {
		return parent, func() {}, nil
	}
	if int64(timeoutSeconds) > int64((1<<63-1)/int64(time.Second)) {
		return nil, nil, fmt.Errorf("timeout_seconds is too large")
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeoutSeconds)*time.Second)
	return ctx, cancel, nil
}
