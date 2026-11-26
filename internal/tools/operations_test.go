package tools

import (
	"context"
	"os"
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

	_, err = registry.runCommand(ctx, runCommandInput{Command: "printf 'failure'; exit 7"})
	if err == nil {
		t.Fatal("runCommand() error = nil, want non-zero exit error")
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
