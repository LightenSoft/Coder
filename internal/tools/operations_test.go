package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/workspace"
)

func TestRunCommandPublishesFailedExecutionStatus(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	activityBroker := activityevents.NewBroker()
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, activityBroker)
	ctx := agentic.WithToolCallContext(context.Background(), agentic.ToolCallContext{
		ID: "call-failed-command", Name: "run_command", Attempt: 1,
	})

	result, err := registry.runCommand(ctx, runCommandInput{Command: "printf 'failure'; exit 7"})
	if err != nil {
		t.Fatalf("runCommand() returned a tool error for a completed process: %v", err)
	}
	if result.Output != "failure" || result.Succeeded || result.ExitCode == nil || *result.ExitCode != 7 || result.Error == "" {
		t.Fatalf("runCommand() outcome = %#v, want captured failed execution with exit code 7", result)
	}
	output := <-activityBroker.Events()
	if output.Type != activityevents.EventOutput || output.Output != "failure" {
		t.Fatalf("stream output event = %#v", output)
	}
	finished := <-activityBroker.Events()
	if finished.Type != activityevents.EventExecutionFinished || finished.CallID != "call-failed-command" || finished.Succeeded || finished.Error == "" {
		t.Fatalf("command completion event = %#v, want failed completion", finished)
	}
}

func TestReadFileReadsCurrentContentsOnEveryCall(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(root, "changing.txt")
	if err := os.WriteFile(filePath, []byte("old contents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	first, err := registry.readFile(readFileInput{Path: "changing.txt"})
	if err != nil {
		t.Fatalf("first readFile() error = %v", err)
	}
	if first.Content != "old contents\n" {
		t.Fatalf("first read content = %q", first.Content)
	}
	if err := os.WriteFile(filePath, []byte("fresh contents\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := registry.readFile(readFileInput{Path: "changing.txt"})
	if err != nil {
		t.Fatalf("second readFile() error = %v", err)
	}
	if second.Content != "fresh contents\n" {
		t.Fatalf("second read content = %q, want the current file contents", second.Content)
	}
}

func TestReadFileSupportsLineOffsetAndLimit(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	content := "one\ntwo\nthree\nfour\n"
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	result, err := registry.readFile(readFileInput{Path: "sample.txt", Offset: 2, Limit: 2})
	if err != nil {
		t.Fatalf("readFile() error = %v", err)
	}
	if result.Content != "two\nthree\n" {
		t.Fatalf("readFile() content = %q, want %q", result.Content, "two\nthree\n")
	}
	if !result.Truncated {
		t.Fatal("readFile() truncated = false, want true because another line remains")
	}
}

func TestReadFileLineLimitDoesNotMarkExactEOFAsTruncated(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("one\ntwo"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	result, err := registry.readFile(readFileInput{Path: "sample.txt", Offset: 1, Limit: 2})
	if err != nil {
		t.Fatalf("readFile() error = %v", err)
	}
	if result.Content != "one\ntwo" || result.Truncated {
		t.Fatalf("readFile() = %#v, want full exact-EOF range without truncation", result)
	}
}

func TestReadFileRejectsInvalidLineRange(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)
	for _, input := range []readFileInput{
		{Path: "sample.txt", Offset: -1},
		{Path: "sample.txt", Limit: -1},
	} {
		if _, err := registry.readFile(input); err == nil {
			t.Fatalf("readFile(%#v) error = nil, want invalid range error", input)
		}
	}
}

func TestReadFileOffsetBeyondEOFReturnsEmptyContent(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.txt"), []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)
	result, err := registry.readFile(readFileInput{Path: "sample.txt", Offset: 10})
	if err != nil {
		t.Fatalf("readFile() error = %v", err)
	}
	if result.Content != "" || result.Truncated {
		t.Fatalf("readFile() = %#v, want empty untruncated result", result)
	}
}

func TestMoveFileMovesRegularFileWithoutOverwriting(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "destination"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	result, err := registry.moveFile(moveFileInput{Source: "source.txt", Destination: "destination/moved.txt"})
	if err != nil {
		t.Fatalf("moveFile() error = %v", err)
	}
	if result.Path != "destination/moved.txt" {
		t.Fatalf("moveFile() path = %q, want destination/moved.txt", result.Path)
	}
	if _, err := os.Stat(filepath.Join(root, "source.txt")); !os.IsNotExist(err) {
		t.Fatalf("source still exists or returned an unexpected error: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(root, "destination", "moved.txt"))
	if err != nil {
		t.Fatalf("read moved file: %v", err)
	}
	if string(content) != "hello" {
		t.Fatalf("moved content = %q, want hello", content)
	}
}

func TestMoveFileRejectsExistingDestinationAndSymlinkSource(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	if _, err := registry.moveFile(moveFileInput{Source: "source.txt", Destination: "existing.txt"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("moveFile() overwrite error = %v, want destination already exists", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "outside-link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := registry.moveFile(moveFileInput{Source: "outside-link.txt", Destination: "moved.txt"}); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("moveFile() symlink error = %v, want non-regular source", err)
	}
	content, err := os.ReadFile(filepath.Join(root, "existing.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "keep" {
		t.Fatalf("existing destination was modified: %q", content)
	}
}

func TestRunCommandPublishesOutputUsingAgenticToolCallMetadata(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	activityBroker := activityevents.NewBroker()
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, activityBroker)
	ctx := agentic.WithToolCallContext(context.Background(), agentic.ToolCallContext{
		ID: "call-agentic-context", Name: "run_command", Attempt: 1,
	})

	result, err := registry.runCommand(ctx, runCommandInput{Command: "printf 'metadata output'"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != "metadata output" {
		t.Fatalf("tool output = %q, want metadata output", result.Output)
	}
	select {
	case output := <-activityBroker.Events():
		if output.Type != activityevents.EventOutput || output.CallID != "call-agentic-context" || output.Output != "metadata output" {
			t.Fatalf("stream output event = %#v", output)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for output event from Agentic tool-call metadata")
	}
	select {
	case finished := <-activityBroker.Events():
		if finished.Type != activityevents.EventExecutionFinished || finished.CallID != "call-agentic-context" || !finished.Succeeded {
			t.Fatalf("execution-finished event = %#v, want success correlated from Agentic metadata", finished)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for execution-finished event from Agentic tool-call metadata")
	}
}

func TestRunCommandPublishesOutputForCurrentToolCall(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	activityBroker := activityevents.NewBroker()
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, activityBroker)
	instrumentation := activityevents.NewInstrumentation(activityBroker)
	ctx, span := instrumentation.StartTool(context.Background(), agentic.ToolOperation{
		Call: agentic.ToolUse{ID: "call-stream", Name: "run_command"}, Attempt: 1,
	})
	ctx = agentic.WithToolCallContext(ctx, agentic.ToolCallContext{ID: "call-stream", Name: "run_command", Attempt: 1})
	started := <-activityBroker.Events()
	if started.Type != activityevents.EventStarted {
		t.Fatalf("first event = %#v, want started", started)
	}

	result, err := registry.runCommand(ctx, runCommandInput{Command: "printf 'streamed output'"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != "streamed output" {
		t.Fatalf("tool output = %q, want streamed output", result.Output)
	}
	output := <-activityBroker.Events()
	if output.Type != activityevents.EventOutput || output.CallID != "call-stream" || output.Output != "streamed output" {
		t.Fatalf("stream output event = %#v", output)
	}
	finished := <-activityBroker.Events()
	if finished.Type != activityevents.EventExecutionFinished || finished.CallID != "call-stream" || !finished.Succeeded {
		t.Fatalf("command completion event = %#v, want successful completion for call-stream", finished)
	}
	span.End(agentic.ToolOperationResult{
		Result: agentic.ToolExecutionResult{
			ToolUseID: "call-stream",
			ToolName:  "run_command",
			Content:   result,
		},
	})
	completed := <-activityBroker.Events()
	if completed.Type != activityevents.EventCompleted || completed.CallID != "call-stream" {
		t.Fatalf("completion event = %#v", completed)
	}
}

func TestRunStreamingProcessPreservesOutputOnNonZeroExit(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil)
	cmd := exec.Command("/bin/sh", "-c", "printf 'compiler diagnostic'; exit 23")
	result, err := registry.runStreamingProcess(context.Background(), cmd)
	if err != nil {
		t.Fatalf("completed non-zero process returned a tool error: %v", err)
	}
	if result.Output != "compiler diagnostic" || result.Succeeded || result.ExitCode == nil || *result.ExitCode != 23 || result.Error == "" {
		t.Fatalf("command outcome = %#v, want captured failure with exit code 23", result)
	}
}

func TestRunStreamingProcessReturnsErrorWhenProcessCannotStart(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil)
	cmd := exec.Command(filepath.Join(t.TempDir(), "does-not-exist"))
	result, err := registry.runStreamingProcess(context.Background(), cmd)
	if err == nil {
		t.Fatal("expected process startup error")
	}
	if result.Output != "" || result.Succeeded {
		t.Fatalf("startup failure outcome = %#v, want empty result and error", result)
	}
}

func TestHighRiskCommandIsBlockedWithoutExecuting(t *testing.T) {
	root := t.TempDir()
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	protectedPath := filepath.Join(root, "protected.txt")
	if err := os.WriteFile(protectedPath, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	broker := approval.NewBroker()
	registry := NewRegistry(w, config.Default(), broker, nil, nil)

	result, err := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "rm protected.txt"})
	if err != nil {
		t.Fatalf("executeAssessedCommand() error = %v", err)
	}
	if !result.Blocked || result.Approval != "blocked" || result.SafetyLevel != "high" {
		t.Fatalf("blocked command result = %+v", result)
	}
	if _, err := os.Stat(protectedPath); err != nil {
		t.Fatalf("blocked command changed the file: %v", err)
	}
	select {
	case request := <-broker.Requests():
		t.Fatalf("high-risk command unexpectedly requested approval: %+v", request.Call)
	default:
	}
}

func TestRegistryAutoDetectsPythonCommandProfile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "pyproject.toml"), []byte("[project]\nname = \"example\"\n"), 0o600); err != nil {
		t.Fatalf("write Python project marker: %v", err)
	}
	w, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil)
	if len(registry.autoApproveCommandProfiles) != 1 || registry.autoApproveCommandProfiles[0] != config.CommandProfilePython {
		t.Fatalf("detected command profiles = %#v, want [python]", registry.autoApproveCommandProfiles)
	}
}

func TestRegistryCopiesEnabledCommandProfiles(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspace.AutoDetectCommandProfiles = false
	cfg.Workspace.AutoApproveCommandProfiles = []string{config.CommandProfilePython}
	registry := NewRegistry(w, cfg, approval.NewBroker(), nil)
	cfg.Workspace.AutoApproveCommandProfiles[0] = "disabled-after-construction"
	if len(registry.autoApproveCommandProfiles) != 1 || registry.autoApproveCommandProfiles[0] != config.CommandProfilePython {
		t.Fatalf("registry command profiles = %#v, want an independent Python profile copy", registry.autoApproveCommandProfiles)
	}
}

func TestLowRiskCommandRunsWithoutApprovalWhenEnabled(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry(w, config.Default(), approval.NewBroker(), nil, nil)

	result, err := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "pwd"})
	if err != nil {
		t.Fatalf("executeAssessedCommand() error = %v", err)
	}
	if result.SafetyLevel != "low" || result.Approval != "automatic" || result.Blocked {
		t.Fatalf("low-risk command result = %+v", result)
	}
}

func TestMediumRiskCommandCarriesRiskAssessmentThroughApproval(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	broker := approval.NewBroker()
	registry := NewRegistry(w, config.Default(), broker, nil, nil)
	resultCh := make(chan commandOutput, 1)
	errCh := make(chan error, 1)
	go func() {
		result, err := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "printf medium && pwd"})
		resultCh <- result
		errCh <- err
	}()

	select {
	case request := <-broker.Requests():
		if request.RiskLevel != "medium" || request.RiskReason == "" {
			t.Fatalf("approval risk assessment = level %q, reason %q", request.RiskLevel, request.RiskReason)
		}
		if err := broker.Resolve(request, true); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for medium-risk command approval")
	}
	select {
	case result := <-resultCh:
		if err := <-errCh; err != nil {
			t.Fatalf("executeAssessedCommand() error = %v", err)
		}
		if result.Approval != "user" || result.SafetyLevel != "medium" || !strings.Contains(result.Output, "medium") {
			t.Fatalf("approved medium-risk command result = %+v", result)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approved medium-risk command result")
	}
}

func TestExactAllowlistedCommandRunsWhenSafeCommandAutoApprovalIsDisabled(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspace.AutoApproveSafeCommands = false
	cfg.Workspace.AutoApproveCommandAllowlist = []string{"echo explicitly trusted"}
	registry := NewRegistry(w, cfg, approval.NewBroker(), nil, nil)

	result, err := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "echo explicitly trusted"})
	if err != nil {
		t.Fatalf("executeAssessedCommand() error = %v", err)
	}
	if result.Output != "explicitly trusted\n" || result.Approval != "automatic" {
		t.Fatalf("explicitly allowlisted result = %+v", result)
	}
}

func TestStrictPolicyRequiresApprovalForKnownSafeCommands(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspace.ApprovalPolicy = config.ApprovalPolicyStrict
	cfg.Workspace.AutoApproveCommandAllowlist = []string{"pwd"}
	broker := approval.NewBroker()
	registry := NewRegistry(w, cfg, broker, nil)
	resultCh := make(chan commandOutput, 1)
	errCh := make(chan error, 1)
	go func() {
		result, runErr := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "pwd"})
		resultCh <- result
		errCh <- runErr
	}()

	select {
	case request := <-broker.Requests():
		if request.Call.Name != "run_command" {
			t.Fatalf("approval request tool = %q, want run_command", request.Call.Name)
		}
		if err := broker.Resolve(request, true); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("strict policy auto-approved a read-only command")
	}
	select {
	case result := <-resultCh:
		if err := <-errCh; err != nil {
			t.Fatalf("executeAssessedCommand() error = %v", err)
		}
		if result.Approval != "user" {
			t.Fatalf("strict command approval = %q, want user", result.Approval)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for strict-policy command result")
	}
}

func TestTrustedPolicyAutoApprovesSimpleWorkspaceCommands(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.Root, "README.md"), []byte("trusted local read"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspace.ApprovalPolicy = config.ApprovalPolicyTrusted
	cfg.Workspace.AutoApproveSafeCommands = false // ignored outside balanced mode
	registry := NewRegistry(w, cfg, approval.NewBroker(), nil)

	result, err := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "cat README.md"})
	if err != nil {
		t.Fatalf("executeAssessedCommand() error = %v", err)
	}
	if result.Output != "trusted local read" || result.SafetyLevel != "medium" || result.Approval != "automatic" {
		t.Fatalf("trusted command result = %+v", result)
	}
}

func TestTrustedPolicyStillRequiresApprovalForNetworkCommands(t *testing.T) {
	w, err := workspace.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Workspace.ApprovalPolicy = config.ApprovalPolicyTrusted
	broker := approval.NewBroker()
	registry := NewRegistry(w, cfg, broker, nil)
	resultCh := make(chan commandOutput, 1)
	errCh := make(chan error, 1)
	go func() {
		result, runErr := registry.executeAssessedCommand(context.Background(), runCommandInput{Command: "curl https://example.com"})
		resultCh <- result
		errCh <- runErr
	}()

	select {
	case request := <-broker.Requests():
		if request.RiskLevel != "medium" {
			t.Fatalf("network command risk = %q, want medium", request.RiskLevel)
		}
		if err := broker.Resolve(request, false); err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("trusted policy did not require approval for a network command")
	}
	select {
	case <-resultCh:
		if err := <-errCh; err == nil {
			t.Fatal("rejected network command unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for network-command rejection")
	}
}
