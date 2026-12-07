package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func TestRunHelpAndVersionRemainNonInteractive(t *testing.T) {
	originalStdout, originalStderr := os.Stdout, os.Stderr
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	stderrReader, stderrWriter, err := os.Pipe()
	if err != nil {
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
		t.Fatalf("create stderr pipe: %v", err)
	}

	os.Stdout, os.Stderr = stdoutWriter, stderrWriter
	helpErr := run([]string{"--help"})
	versionErr := run([]string{"--version"})
	_ = stdoutWriter.Close()
	_ = stderrWriter.Close()
	os.Stdout, os.Stderr = originalStdout, originalStderr

	stdout, readStdoutErr := io.ReadAll(stdoutReader)
	stderr, readStderrErr := io.ReadAll(stderrReader)
	_ = stdoutReader.Close()
	_ = stderrReader.Close()

	if helpErr != nil {
		t.Fatalf("run(--help) error = %v", helpErr)
	}
	if versionErr != nil {
		t.Fatalf("run(--version) error = %v", versionErr)
	}
	if readStdoutErr != nil {
		t.Fatalf("read stdout: %v", readStdoutErr)
	}
	if readStderrErr != nil {
		t.Fatalf("read stderr: %v", readStderrErr)
	}
	if !strings.Contains(string(stderr), "Usage: coder [options]") {
		t.Fatalf("help output missing usage: %q", stderr)
	}
	if !strings.Contains(string(stdout), "coder "+version) {
		t.Fatalf("version output = %q, want coder %s", stdout, version)
	}
}
