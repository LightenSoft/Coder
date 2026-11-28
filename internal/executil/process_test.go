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
	if !result.Started || !result.ExitCodeKnown || result.ExitCode != 7 {
		t.Fatalf("process metadata = %#v, want started process with exit code 7", result)
	}
}

func TestRunStreamingForwardsCapturedOutputAsItArrives(t *testing.T) {
	cmd := exec.Command("sh", "-c", "printf 'first'; sleep 0.02; printf ' second'")
	var streamed strings.Builder
	result, err := RunStreaming(cmd, 1024, func(chunk []byte) {
		_, _ = streamed.Write(chunk)
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Output != "first second" {
		t.Fatalf("captured output = %q, want %q", result.Output, "first second")
	}
	if got := streamed.String(); got != result.Output {
		t.Fatalf("streamed output = %q, want %q", got, result.Output)
	}
}

func TestRunStreamingDoesNotEmitBytesBeyondCaptureLimit(t *testing.T) {
	cmd := exec.Command("sh", "-c", "printf 'abcdefghij'")
	var streamed strings.Builder
	result, err := RunStreaming(cmd, 5, func(chunk []byte) {
		_, _ = streamed.Write(chunk)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("expected output to be marked truncated")
	}
	if got := streamed.String(); got != "abcde" {
		t.Fatalf("streamed output = %q, want captured prefix %q", got, "abcde")
	}
}
