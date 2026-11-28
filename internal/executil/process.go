// Package executil contains shared helpers for bounded local and remote command output.
package executil

import (
	"bytes"
	"os/exec"
	"sync"
)

type Result struct {
	Output        string
	Truncated     bool
	Started       bool
	ExitCode      int
	ExitCodeKnown bool
}

// Run captures stdout and stderr into one bounded buffer. The command's exit
// error is returned alongside any output captured before it failed.
func Run(cmd *exec.Cmd, limit int) (Result, error) {
	return RunStreaming(cmd, limit, nil)
}

// RunStreaming captures bounded output and forwards each captured chunk as it
// arrives. The callback runs outside the buffer lock and must not retain the
// supplied byte slice without copying it.
func RunStreaming(cmd *exec.Cmd, limit int, onOutput func([]byte)) (Result, error) {
	var output boundedBuffer
	output.limit = limit
	output.onOutput = onOutput
	cmd.Stdout = &output
	cmd.Stderr = &output

	err := cmd.Run()
	captured := output.snapshot()
	truncated := output.wasTruncated()
	if truncated {
		captured += "\n[output truncated by Coder]"
	}
	result := Result{
		Output:    captured,
		Truncated: truncated,
		Started:   cmd.Process != nil,
		ExitCode:  -1,
	}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
		result.ExitCodeKnown = true
	}
	return result, err
}

type boundedBuffer struct {
	mu        sync.Mutex
	data      bytes.Buffer
	limit     int
	truncated bool
	onOutput  func([]byte)
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	original := len(p)
	if b.limit < 1 {
		b.limit = 64 * 1024
	}
	remaining := min(b.limit-b.data.Len(), len(p))
	if remaining > 0 {
		_, _ = b.data.Write(p[:remaining])
	}
	if original > remaining {
		b.truncated = true
	}
	onOutput := b.onOutput
	var chunk []byte
	if onOutput != nil && remaining > 0 {
		chunk = append([]byte(nil), p[:remaining]...)
	}
	b.mu.Unlock()

	if len(chunk) > 0 && onOutput != nil {
		onOutput(chunk)
	}
	return original, nil
}

func (b *boundedBuffer) snapshot() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func (b *boundedBuffer) wasTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}
