package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/config"
)

func TestNewRejectsInvalidWorkspaceBeforeCreatingSessions(t *testing.T) {
	root := t.TempDir()
	sessionsDir := filepath.Join(root, "sessions")
	cfg := config.Default()
	cfg.Sessions.Directory = sessionsDir

	_, err := New(context.Background(), Options{
		Config:        cfg,
		ConfigPath:    filepath.Join(root, "config.toml"),
		WorkspaceRoot: filepath.Join(root, "missing-workspace"),
	})
	if err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Fatalf("New() error = %v, want invalid workspace error", err)
	}
	if _, statErr := os.Stat(sessionsDir); !os.IsNotExist(statErr) {
		t.Fatalf("session directory should not be created for an invalid workspace; stat error = %v", statErr)
	}
}

func TestCloseIsIdempotentAndCancelsRuntimeContext(t *testing.T) {
	appContext, cancel := context.WithCancel(context.Background())
	r := &Runtime{AppContext: appContext, cancelApp: cancel}

	r.Close(nil)
	r.Close(nil)

	select {
	case <-appContext.Done():
	default:
		t.Fatal("runtime context was not cancelled")
	}
}

func TestNewConstructsResolvedRuntimeWithoutTerminalHost(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "runtime-test-model"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")

	runtime, err := New(context.Background(), Options{
		Config:        cfg,
		ConfigPath:    filepath.Join(root, "config.toml"),
		WorkspaceRoot: workspaceRoot,
		Version:       "test",
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer runtime.Close(nil)

	if runtime.Engine == nil {
		t.Fatal("runtime engine was not initialized")
	}
	if runtime.Service == nil {
		t.Fatal("runtime engine service was not initialized")
	}
	if runtime.Workspace == nil || runtime.Sessions == nil {
		t.Fatal("runtime workspace and session store must be initialized")
	}
	if runtime.SessionID == "" {
		t.Fatal("runtime session ID is empty")
	}
	if runtime.Approval == nil || runtime.Activity == nil || runtime.PlanEvents == nil {
		t.Fatal("runtime event and approval services must be initialized")
	}
	select {
	case <-runtime.AppContext.Done():
		t.Fatal("runtime context was cancelled during construction")
	default:
	}
}
