package main

import (
	"bytes"
	"testing"
)

func TestParseCLIOptions(t *testing.T) {
	parsed, err := parseCLI([]string{
		"--config", "/tmp/coder.toml",
		"--workspace", "/tmp/project",
	})
	if err != nil {
		t.Fatalf("parseCLI() error = %v", err)
	}
	if parsed.ConfigPath != "/tmp/coder.toml" {
		t.Errorf("config path = %q, want /tmp/coder.toml", parsed.ConfigPath)
	}
	if parsed.WorkspaceRoot != "/tmp/project" {
		t.Errorf("workspace root = %q, want /tmp/project", parsed.WorkspaceRoot)
	}
}

func TestParseCLIHelpAndVersion(t *testing.T) {
	help, err := parseCLI([]string{"--help"})
	if err != nil {
		t.Fatalf("parseCLI(--help) error = %v", err)
	}
	if !help.ShowHelp {
		t.Fatal("--help did not set ShowHelp")
	}

	version, err := parseCLI([]string{"--version"})
	if err != nil {
		t.Fatalf("parseCLI(--version) error = %v", err)
	}
	if !version.ShowVersion {
		t.Fatalf("--version did not set ShowVersion")
	}
}

func TestRunHelpAndVersionDoNotStartRuntime(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--help"}, &stdout, &stderr); err != nil {
		t.Fatalf("run(--help) error = %v", err)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("Usage: coder-engine")) {
		t.Fatalf("help output missing usage text: %q", stdout.String())
	}

	stdout.Reset()
	if err := run([]string{"--version"}, &stdout, &stderr); err != nil {
		t.Fatalf("run(--version) error = %v", err)
	}
	if !bytes.Contains(stdout.Bytes(), []byte("coder-engine")) {
		t.Fatalf("version output missing binary name: %q", stdout.String())
	}
}

func TestParseCLIRejectsUnexpectedArguments(t *testing.T) {
	if _, err := parseCLI([]string{"extra"}); err == nil {
		t.Fatal("unexpected positional argument was accepted")
	}
}
