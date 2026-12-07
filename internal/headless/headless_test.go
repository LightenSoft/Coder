package headless

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/protocol"
)

func TestRunEmitsReadyMessageAndSupportsControlHandshake(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "headless-test-model"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")
	configPath := filepath.Join(root, "config.toml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("save test configuration: %v", err)
	}

	reader, writer := io.Pipe()
	defer reader.Close()
	stdin, stdinWriter := io.Pipe()
	defer stdinWriter.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, Options{
			ConfigPath:    configPath,
			WorkspaceRoot: workspaceRoot,
			Stdin:         stdin,
			Stdout:        writer,
			Stderr:        io.Discard,
			Version:       "test-version",
		})
		_ = writer.Close()
		done <- err
	}()

	stdoutReader := bufio.NewReader(reader)
	line, err := stdoutReader.ReadString('\n')
	if err != nil {
		cancel()
		t.Fatalf("read readiness message: %v", err)
	}
	var ready ReadyMessage
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		cancel()
		t.Fatalf("decode readiness message: %v", err)
	}
	if ready.Type != "ready" {
		t.Errorf("message type = %q, want ready", ready.Type)
	}
	if ready.Version != "test-version" {
		t.Errorf("binary version = %q", ready.Version)
	}
	if ready.Protocol != protocol.Name {
		t.Errorf("protocol = %q, want %q", ready.Protocol, protocol.Name)
	}
	if ready.ProtocolVersion != protocol.CurrentVersion {
		t.Errorf("protocol version = %+v, want %+v", ready.ProtocolVersion, protocol.CurrentVersion)
	}
	canonicalWorkspaceRoot, err := filepath.EvalSymlinks(workspaceRoot)
	if err != nil {
		t.Fatalf("resolve workspace path: %v", err)
	}
	if ready.Workspace != canonicalWorkspaceRoot {
		t.Errorf("workspace = %q, want canonical path %q", ready.Workspace, canonicalWorkspaceRoot)
	}
	if ready.SessionID == "" {
		t.Error("readiness message has an empty session ID")
	}
	if ready.Provider != cfg.Model.Provider || ready.Model != cfg.Model.Model {
		t.Errorf("model identity = %s/%s, want %s/%s", ready.Provider, ready.Model, cfg.Model.Provider, cfg.Model.Model)
	}

	decoder := protocol.NewDecoder(stdoutReader)
	initializeParams, err := json.Marshal(protocol.InitializeParams{
		Client:            protocol.ClientInfo{Name: "coder-ide", Version: "test-version"},
		SupportedVersions: []protocol.Version{protocol.CurrentVersion},
		Capabilities: []protocol.Capability{
			{Name: "health.get", Required: true},
			{Name: "shutdown", Required: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := protocol.WriteMessage(stdinWriter, protocol.Request{
		Protocol: protocol.Name, Version: protocol.CurrentVersion, Type: protocol.MessageRequest,
		ID: "initialize-1", Method: "initialize", Params: initializeParams,
	}); err != nil {
		t.Fatalf("write initialize request: %v", err)
	}
	message, err := decoder.Read()
	if err != nil {
		t.Fatalf("read initialize response: %v", err)
	}
	initializeResponse, ok := message.(protocol.Response)
	if !ok || initializeResponse.ID != "initialize-1" {
		t.Fatalf("initialize response = %#v", message)
	}
	var initializeResult protocol.InitializeResult
	if err := json.Unmarshal(initializeResponse.Result, &initializeResult); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if initializeResult.ProtocolVersion != protocol.CurrentVersion ||
		len(initializeResult.Capabilities) != 2 {
		t.Fatalf("initialize result = %#v", initializeResult)
	}

	if err := protocol.WriteMessage(stdinWriter, protocol.Request{
		Protocol: protocol.Name, Version: protocol.CurrentVersion, Type: protocol.MessageRequest,
		ID: "health-1", Method: "health.get", Params: json.RawMessage("{}"),
	}); err != nil {
		t.Fatalf("write health request: %v", err)
	}
	message, err = decoder.Read()
	if err != nil {
		t.Fatalf("read health response: %v", err)
	}
	healthResponse, ok := message.(protocol.Response)
	if !ok || healthResponse.ID != "health-1" {
		t.Fatalf("health response = %#v", message)
	}
	var health map[string]any
	if err := json.Unmarshal(healthResponse.Result, &health); err != nil {
		t.Fatalf("decode health result: %v", err)
	}
	if health["state"] != "ready" || health["workspace"] != canonicalWorkspaceRoot {
		t.Fatalf("health result = %#v, want canonical workspace %q", health, canonicalWorkspaceRoot)
	}

	// Unknown methods must return a typed error rather than hang the host or
	// be mistaken for an accepted operation.
	if err := protocol.WriteMessage(stdinWriter, protocol.Request{
		Protocol: protocol.Name, Version: protocol.CurrentVersion, Type: protocol.MessageRequest,
		ID: "unsupported-1", Method: "future.unsupported", Params: json.RawMessage("{}"),
	}); err != nil {
		t.Fatalf("write unsupported method request: %v", err)
	}
	message, err = decoder.Read()
	if err != nil {
		t.Fatalf("read unsupported method response: %v", err)
	}
	unsupported, ok := message.(protocol.ErrorMessage)
	if !ok || unsupported.ID != "unsupported-1" || unsupported.Error.Code != "method_not_found" {
		t.Fatalf("unsupported method response = %#v", message)
	}

	if err := protocol.WriteMessage(stdinWriter, protocol.Request{
		Protocol: protocol.Name, Version: protocol.CurrentVersion, Type: protocol.MessageRequest,
		ID: "shutdown-1", Method: "shutdown", Params: json.RawMessage("{}"),
	}); err != nil {
		t.Fatalf("write shutdown request: %v", err)
	}
	message, err = decoder.Read()
	if err != nil {
		t.Fatalf("read shutdown response: %v", err)
	}
	shutdownResponse, ok := message.(protocol.Response)
	if !ok || shutdownResponse.ID != "shutdown-1" {
		t.Fatalf("shutdown response = %#v", message)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() after protocol shutdown = %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("headless runtime did not shut down within its bounded cleanup window")
	}
}

func TestRunRequiresConfiguredModelWithoutWritingHandshake(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "missing-config.toml")
	var stdout strings.Builder
	err := Run(context.Background(), Options{
		ConfigPath: configPath,
		Stdout:     &stdout,
		Stderr:     io.Discard,
	})
	if err == nil || !strings.Contains(err.Error(), "model.model must be configured") {
		t.Fatalf("Run() error = %v, want missing model configuration", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("startup failure wrote to stdout: %q", stdout.String())
	}
}

func TestRunCleansUpOnCleanStdinEOF(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "headless-eof-test-model"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")
	configPath := filepath.Join(root, "config.toml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("save test configuration: %v", err)
	}

	stdoutReader, stdoutWriter := io.Pipe()
	stdinReader, stdinWriter := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := Run(ctx, Options{
			ConfigPath:    configPath,
			WorkspaceRoot: workspaceRoot,
			Stdin:         stdinReader,
			Stdout:        stdoutWriter,
			Stderr:        io.Discard,
			Version:       "eof-test-version",
		})
		_ = stdoutWriter.Close()
		done <- err
	}()

	line, err := bufio.NewReader(stdoutReader).ReadString('\n')
	if err != nil {
		_ = stdinWriter.Close()
		t.Fatalf("read readiness message: %v", err)
	}
	var ready ReadyMessage
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		_ = stdinWriter.Close()
		t.Fatalf("decode readiness message: %v", err)
	}
	if ready.Type != "ready" {
		_ = stdinWriter.Close()
		t.Fatalf("readiness type = %q, want ready", ready.Type)
	}

	if err := stdinWriter.Close(); err != nil {
		t.Fatalf("close host stdin: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run() after clean stdin EOF = %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("headless runtime did not clean up after host stdin EOF")
	}
	_ = stdoutReader.Close()
}
