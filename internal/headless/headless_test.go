package headless

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/protocol"
)

func TestRunEmitsReadyMessageAndStopsOnCancellation(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "headless-test-model"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")
	configPath := filepath.Join(root, "config.toml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("save test configuration: %v", err)
	}

	reader, writer := io.Pipe()
	defer reader.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, Options{
			ConfigPath:    configPath,
			WorkspaceRoot: workspaceRoot,
			Stdout:        writer,
			Stderr:        io.Discard,
			Version:       "test-version",
		})
		_ = writer.Close()
		done <- err
	}()

	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		cancel()
		t.Fatalf("read readiness message: %v", err)
	}
	var ready ReadyMessage
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		cancel()
		t.Fatalf("decode readiness message: %v", err)
	}
	if ready.Type != "ready" {
		t.Errorf("message type = %q, want ready", ready.Type)
	}
	if ready.Version != "test-version" {
		t.Errorf("binary version = %q", ready.Version)
	}
	if ready.Protocol != protocol.Name {
		t.Errorf("protocol = %q, want %q", ready.Protocol, protocol.Name)
	}
	if ready.ProtocolVersion != protocol.CurrentVersion {
		t.Errorf("protocol version = %+v, want %+v", ready.ProtocolVersion, protocol.CurrentVersion)
	}
	if ready.Workspace != workspaceRoot {
		t.Errorf("workspace = %q, want %q", ready.Workspace, workspaceRoot)
	}
	if ready.SessionID == "" {
		t.Error("readiness message has an empty session ID")
	}
	if ready.Provider != cfg.Model.Provider || ready.Model != cfg.Model.Model {
		t.Errorf("model identity = %s/%s, want %s/%s", ready.Provider, ready.Model, cfg.Model.Provider, cfg.Model.Model)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() after cancellation = %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("headless runtime did not shut down within its bounded cleanup window")
	}
	remaining, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read remaining stdout: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("stdout contains data after readiness line: %q", remaining)
	}
}

func TestRunRequiresConfiguredModelWithoutWritingHandshake(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "missing-config.toml")
	var stdout strings.Builder
	err := Run(context.Background(), Options{
		ConfigPath: configPath,
		Stdout:     &stdout,
		Stderr:     io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "model.model must be configured") {
		t.Fatalf("Run() error = %v, want missing model configuration", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("startup failure wrote to stdout: %q", stdout.String())
	}
}
