package executil

import (
	"os/exec"
	"strings"
	"testing"
)

func TestRunCapturesAndTruncatesOutput(t *testing.T) {
	cmd := exec.Command("sh", "-c", "printf 'abcdefghij'")
	result, err := Run(cmd, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("expected output to be marked truncated")
	}
	if !strings.HasPrefix(result.Output, "abcde") {
		t.Fatalf("unexpected captured output: %q", result.Output)
	}
	if !strings.Contains(result.Output, "output truncated") {
		t.Fatalf("missing truncation marker: %q", result.Output)
	}
}

func TestRunReturnsOutputOnCommandFailure(t *testing.T) {
	cmd := exec.Command("sh", "-c", "printf 'failure'; exit 7")
	result, err := Run(cmd, 1024)
	if err == nil {
		t.Fatal("expected command failure")
	}
	if result.Output != "failure" {
		t.Fatalf("unexpected captured output: %q", result.Output)
	}
}
