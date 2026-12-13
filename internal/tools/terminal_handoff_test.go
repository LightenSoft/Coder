package tools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveTerminalHandoffDirectoryKeepsPathsInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "packages", "api")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := resolveTerminalHandoffDirectory(root, "packages/api")
	if err != nil {
		t.Fatalf("resolve nested path: %v", err)
	}
	if got != nested {
		t.Fatalf("resolved path = %q, want %q", got, nested)
	}
	rootPath, err := resolveTerminalHandoffDirectory(root, "")
	if err != nil {
		t.Fatalf("resolve workspace root: %v", err)
	}
	if rootPath != root {
		t.Fatalf("root path = %q, want %q", rootPath, root)
	}
}

func TestResolveTerminalHandoffDirectoryRejectsOutsideAndMissingPaths(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if _, err := resolveTerminalHandoffDirectory(root, outside); err == nil {
		t.Fatal("outside directory was accepted")
	}
	if _, err := resolveTerminalHandoffDirectory(root, filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing directory was accepted")
	}
}

func TestResolveTerminalHandoffDirectoryRejectsSymlinkEscape(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := resolveTerminalHandoffDirectory(root, "outside"); err == nil {
		t.Fatal("symlink escaping the workspace was accepted")
	}
}

func TestValidateTerminalHandoffCommand(t *testing.T) {
	for _, command := range []string{"", "   ", "echo safe\nrm -rf /", "echo safe\tcommand", strings.Repeat("x", maxTerminalHandoffCommandBytes+1)} {
		if _, err := validateTerminalHandoffCommand(command); err == nil {
			t.Errorf("command %q was accepted", command)
		}
	}
	if got, err := validateTerminalHandoffCommand("  go test ./...  "); err != nil || got != "go test ./..." {
		t.Fatalf("validate command = %q, %v", got, err)
	}
}
