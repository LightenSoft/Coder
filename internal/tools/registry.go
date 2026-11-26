package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/executil"
	"github.com/ubpat16/coder/internal/session"
	sshclient "github.com/ubpat16/coder/internal/ssh"
	"github.com/ubpat16/coder/internal/websearch"
	"github.com/ubpat16/coder/internal/workspace"
)

type Registry struct {
	workspace                *workspace.Workspace
	limits                   config.LimitsConfig
	ssh                      sshclient.Client
	approval                 *approval.Broker
	activity                 *activityevents.Broker
	webConfig                config.WebConfig
	web                      websearch.Provider
	plans                    *session.Store
	autoApproveFileMutations bool
	semaphore                chan struct{}
}

func NewRegistry(w *workspace.Workspace, cfg config.Config, broker *approval.Broker, plans *session.Store, activityBrokers ...*activityevents.Broker) *Registry {
	var activityBroker *activityevents.Broker
	if len(activityBrokers) > 0 {
		activityBroker = activityBrokers[0]
	}
	return &Registry{
		workspace: w, limits: cfg.Limits, webConfig: cfg.Web, plans: plans,
		autoApproveFileMutations: cfg.Workspace.AutoApproveFileMutations,
		ssh:                      sshclient.Client{Binary: cfg.SSH.Binary}, approval: broker, activity: activityBroker,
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
	if err := addAuto(agent, "read_file", "Read a UTF-8 text file within the workspace. Large files are truncated at the configured output limit.", func(ctx context.Context, in readFileInput) (readFileOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return readFileOutput{}, err
		}
		defer r.release()
		return r.readFile(in)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "git_status", "Show the current Git working tree status. Read-only.", func(ctx context.Context, in emptyInput) (commandOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return commandOutput{}, err
		}
		defer r.release()
		return r.fixedCommand(ctx, "git", "status", "--short", "--branch")
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "git_diff", "Show the current unstaged and staged Git diff. Read-only.", func(ctx context.Context, in gitDiffInput) (commandOutput, error) {
		if err := r.acquire(ctx); err != nil {
			return commandOutput{}, err
		}
		defer r.release()
		args := []string{"diff", "--no-ext-diff", "--no-color"}
		if in.Staged {
			args = append(args, "--cached")
		}
		if in.Path != "" {
			path, err := r.workspace.Resolve(in.Path, false)
			if err != nil {
				return commandOutput{}, err
			}
			rel, _ := filepath.Rel(r.workspace.Root, path)
			args = append(args, "--", rel)
		}
		return r.fixedCommand(ctx, "git", args...)
	}); err != nil {
		return err
	}
	return nil
}

func (r *Registry) addApprovalTools(agent *agentic.Agent, sshEnabled bool) error {
	if err := addApproval(agent, r.approval, "run_command", "Execute a Bash command in the workspace. No execution time limit is applied by default; set timeout_seconds only when a bounded run is desired. This runs with the current user's operating-system permissions and requires approval every time.", func(ctx context.Context, in runCommandInput) (commandOutput, error) {
		if err := r.requireApprovedPlan(ctx); err != nil {
			return commandOutput{}, err
		}
		if err := r.acquire(ctx); err != nil {
			return commandOutput{}, err
		}
		defer r.release()
		return r.runCommand(ctx, in)
	}); err != nil {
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
// Shell and SSH commands always continue to use addApproval.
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
	return commandOutput{Output: result.Output, Truncated: result.Truncated}, err
}

func (r *Registry) runStreamingProcess(ctx context.Context, cmd *exec.Cmd) (commandOutput, error) {
	result, err := executil.RunStreaming(cmd, r.limits.MaxOutputBytes, func(output []byte) {
		r.publishCommandOutput(ctx, output)
	})
	if result.Truncated {
		r.publishCommandOutput(ctx, []byte("\n[output truncated by Coder]\n"))
	}
	r.publishCommandFinished(ctx, result.Output, err)
	if err != nil {
		return commandOutput{Output: result.Output, Truncated: result.Truncated}, fmt.Errorf("%s: %w", cmd.Path, err)
	}
	return commandOutput{Output: result.Output, Truncated: result.Truncated}, nil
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
	r.activity.Publish(ctx, activityevents.Event{
		Type: activityevents.EventOutput, CallID: callID, Output: string(output), At: time.Now(),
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
	if callID == "" {
		return
	}
	name := ""
	if call, ok := agentic.CurrentToolCall(ctx); ok {
		name = call.Name
	}
	event := activityevents.Event{
		Type: activityevents.EventExecutionFinished, CallID: callID, Name: name,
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
