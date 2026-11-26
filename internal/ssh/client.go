package ssh

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	"github.com/ubpat16/coder/internal/executil"
)

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9._@-]+$`)

type Client struct {
	Binary string
}

func (c Client) Exec(ctx context.Context, host, command string, outputLimit int) (executil.Result, error) {
	return c.ExecStreaming(ctx, host, command, outputLimit, nil)
}

func (c Client) ExecStreaming(ctx context.Context, host, command string, outputLimit int, onOutput func([]byte)) (executil.Result, error) {
	host = strings.TrimSpace(host)
	if host == "" || strings.HasPrefix(host, "-") || !hostPattern.MatchString(host) {
		return executil.Result{}, fmt.Errorf("invalid SSH host or alias %q", host)
	}
	if strings.TrimSpace(command) == "" {
		return executil.Result{}, fmt.Errorf("remote command must not be empty")
	}
	binary := c.Binary
	if binary == "" {
		binary = "ssh"
	}
	cmd := exec.CommandContext(ctx, binary, "-T", "-o", "BatchMode=yes", host, command)
	result, err := executil.RunStreaming(cmd, outputLimit, onOutput)
	if err != nil {
		return result, fmt.Errorf("command failed: %w", err)
	}
	return result, nil
}
