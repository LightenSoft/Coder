// Package executil contains shared helpers for bounded local and remote command output.
package executil

import (
	"bytes"
	"os/exec"
	"sync"
)

type Result struct {
	Output    string
	Truncated bool
}

// Run captures stdout and stderr into one bounded buffer. The command's exit
// error is returned alongside any output captured before it failed.
func Run(cmd *exec.Cmd, limit int) (Result, error) {
	var output boundedBuffer
	output.limit = limit
	cmd.Stdout = &output
	cmd.Stderr = &output

	err := cmd.Run()
	captured := output.snapshot()
	if output.truncated {
		captured += "\n[output truncated by Coder]"
	}
	return Result{Output: captured, Truncated: output.truncated}, err
}

type boundedBuffer struct {
	mu        sync.Mutex
	data      bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	original := len(p)
	if b.limit < 1 {
		b.limit = 64 * 1024
	}
	remaining := b.limit - b.data.Len()
	if remaining > len(p) {
		remaining = len(p)
	}
	if remaining > 0 {
		_, _ = b.data.Write(p[:remaining])
	}
	if original > remaining {
		b.truncated = true
	}
	return original, nil
}

func (b *boundedBuffer) snapshot() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}
