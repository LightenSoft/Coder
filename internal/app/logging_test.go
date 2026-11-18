package app

import (
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigureLoggingWritesSlogAndStandardLogsToProtectedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "coder.log")
	restore, err := configureLoggingAt(path)
	if err != nil {
		t.Fatalf("configureLoggingAt() error = %v", err)
	}
	slog.Warn("provider retry diagnostic", "attempt", 2)
	log.Print("standard logger diagnostic")
	if err := restore(); err != nil {
		t.Fatalf("restore logging: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	contents := string(data)
	for _, expected := range []string{"provider retry diagnostic", "standard logger diagnostic"} {
		if !strings.Contains(contents, expected) {
			t.Errorf("log file does not contain %q: %s", expected, contents)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat log file: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("log file permissions = %04o, want 0600", got)
	}
}
