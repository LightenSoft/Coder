package instructions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadLayersInstructionsInDeterministicOrder(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()
	t.Setenv("HOME", home)

	writeInstruction(t, filepath.Join(home, ".coder", "AGENTS.md"), "global rule")
	writeInstruction(t, filepath.Join(home, ".coder", "AGENTS.override.md"), "global override")
	writeInstruction(t, filepath.Join(workspace, "AGENTS.md"), "root rule")
	writeInstruction(t, filepath.Join(workspace, "AGENTS.override.md"), "root override")
	writeInstruction(t, filepath.Join(workspace, "backend", "AGENTS.md"), "backend rule")
	writeInstruction(t, filepath.Join(workspace, "backend", "AGENTS.override.md"), "backend override")
	writeInstruction(t, filepath.Join(workspace, "frontend", "AGENTS.md"), "frontend rule")

	got, err := Load(workspace)
	if err != nil {
		t.Fatal(err)
	}
	ordered := []string{
		"global rule", "global override", "root rule", "root override",
		"backend rule", "backend override", "frontend rule",
	}
	last := -1
	for _, expected := range ordered {
		index := strings.Index(got, expected)
		if index < 0 {
			t.Fatalf("instructions missing %q in:\n%s", expected, got)
		}
		if index <= last {
			t.Fatalf("instruction %q was not layered in the expected order:\n%s", expected, got)
		}
		last = index
	}
}

func writeInstruction(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
