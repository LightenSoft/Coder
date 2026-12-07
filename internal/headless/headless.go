// Package headless provides the non-interactive process host for Coder's
// reusable application runtime. It deliberately has no dependency on the TUI.
package headless

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/protocol"
	applicationruntime "github.com/ubpat16/coder/internal/runtime"
	"github.com/ubpat16/coder/internal/workspace"
)

// Options contains the resolved process inputs and output streams.
type Options struct {
	ConfigPath    string
	WorkspaceRoot string
	Version       string
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
}

// ReadyMessage is the bootstrap prelude written once runtime construction
// succeeds. Its protocol fields advertise the envelope version for initialize.
type ReadyMessage struct {
	Type            string           "json:\"type\""
	Version         string           "json:\"version\""
	Protocol        string           "json:\"protocol\""
	ProtocolVersion protocol.Version "json:\"protocol_version\""
	Workspace       string           "json:\"workspace\""
	SessionID       string           "json:\"session_id\""
	Provider        string           "json:\"provider\""
	Model           string           "json:\"model\""
}

// Run loads an already-configured model, creates the shared runtime, writes a
// single readiness message to stdout, then serves the initialize/health/shutdown
// lifecycle control protocol over stdin/stdout.
//
// It never discovers models, prompts on stdin, persists configuration changes,
// or initializes Bubble Tea. Parent cancellation, stdin EOF, or the explicit
// shutdown method triggers the runtime's bounded resource cleanup.
func Run(ctx context.Context, opts Options) (runErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	restoreLogging := routeDiagnosticsTo(opts.Stderr)
	defer restoreLogging()

	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	configPath := strings.TrimSpace(opts.ConfigPath)
	if configPath == "" {
		var err error
		configPath, err = config.DefaultPath()
		if err != nil {
			return fmt.Errorf("resolve default configuration path: %w", err)
		}
	}
	configPath, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("resolve configuration path: %w", err)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("validate configuration: %w", err)
	}
	if strings.TrimSpace(cfg.Model.Model) == "" {
		return fmt.Errorf("model.model must be configured before starting coder-engine (config: %s)", configPath)
	}
	if strings.TrimSpace(cfg.Model.BaseURL) == "" {
		return fmt.Errorf("model.base_url must be configured before starting coder-engine (config: %s)", configPath)
	}

	workspaceRoot := strings.TrimSpace(opts.WorkspaceRoot)
	if workspaceRoot == "" {
		workspaceRoot = strings.TrimSpace(cfg.Workspace.Root)
	}
	if workspaceRoot == "" {
		workspaceRoot = "."
	}
	resolvedWorkspace, err := workspace.New(workspaceRoot)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	if err := runCtx.Err(); err != nil {
		return nil
	}

	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "dev"
	}
	appRuntime, err := applicationruntime.New(runCtx, applicationruntime.Options{
		Config:        cfg,
		ConfigPath:    configPath,
		WorkspaceRoot: resolvedWorkspace.Root,
		Version:       version,
	})
	if err != nil {
		return fmt.Errorf("initialize headless engine runtime: %w", err)
	}
	defer func() {
		appRuntime.Close(runErr)
	}()

	if err := runCtx.Err(); err != nil {
		return nil
	}

	ready := ReadyMessage{
		Type:            "ready",
		Version:         version,
		Protocol:        protocol.Name,
		ProtocolVersion: protocol.CurrentVersion,
		Workspace:       appRuntime.Workspace.Root,
		SessionID:       appRuntime.SessionID,
		Provider:        appRuntime.Config.Model.Provider,
		Model:           appRuntime.Config.Model.Model,
	}
	encoder := json.NewEncoder(opts.Stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(ready); err != nil {
		return fmt.Errorf("write startup readiness message: %w", err)
	}

	return serveControlProtocol(runCtx, cancelRun, opts.Stdin, opts.Stdout, appRuntime.Service, version)
}

// routeDiagnosticsTo keeps slog and the standard logger off stdout, which is
// reserved for machine-readable bootstrap and protocol output.
func routeDiagnosticsTo(stderr io.Writer) func() {
	previousSlog := slog.Default()
	previousLogWriter := log.Writer()
	previousLogFlags := log.Flags()
	previousLogPrefix := log.Prefix()

	slog.SetDefault(slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))
	log.SetOutput(stderr)

	return func() {
		slog.SetDefault(previousSlog)
		log.SetOutput(previousLogWriter)
		log.SetFlags(previousLogFlags)
		log.SetPrefix(previousLogPrefix)
	}
}
