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
		Config: cfg,
		ConfigPath: filepath.Join(root, "config.toml"),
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
