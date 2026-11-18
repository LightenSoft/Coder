package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const AppName = "coder"

type Config struct {
	Agent     AgentConfig     `toml:"agent"`
	Model     ModelConfig     `toml:"model"`
	Workspace WorkspaceConfig `toml:"workspace"`
	SSH       SSHConfig       `toml:"ssh"`
	Sessions  SessionsConfig  `toml:"sessions"`
	Limits    LimitsConfig    `toml:"limits"`
	TUI       TUIConfig       `toml:"tui"`
}

type AgentConfig struct {
	Name          string `toml:"name"`
	MaxIterations int    `toml:"max_iterations"`
	Planning      string `toml:"planning"`
}

type ModelConfig struct {
	Provider              string `toml:"provider"`
	BaseURL               string `toml:"base_url"`
	Model                 string `toml:"model"`
	APIKey                string `toml:"api_key"`
	RequestTimeoutSeconds int    `toml:"request_timeout_seconds"`
}

type WorkspaceConfig struct {
	Root           string `toml:"root"`
	ApprovalPolicy string `toml:"approval_policy"`
}

type SSHConfig struct {
	Enabled bool   `toml:"enabled"`
	Binary  string `toml:"binary"`
}

type SessionsConfig struct {
	Directory string `toml:"directory"`
}

type LimitsConfig struct {
	CommandTimeoutSeconds int `toml:"command_timeout_seconds"`
	MaxOutputBytes        int `toml:"max_output_bytes"`
	MaxConcurrentTools    int `toml:"max_concurrent_tools"`
	HistoryTokenBudget    int `toml:"history_token_budget"`
	SummaryAfterMessages  int `toml:"summary_after_messages"`
}

type TUIConfig struct {
	Verbose             bool `toml:"verbose"`
	CompactToolActivity bool `toml:"compact_tool_activity"`
}

func Default() Config {
	return Config{
		Agent: AgentConfig{Name: "coder", MaxIterations: 30, Planning: "automatic"},
		Model: ModelConfig{
			Provider: "lm_studio", BaseURL: "http://localhost:1234/v1",
			APIKey: "lm-studio", RequestTimeoutSeconds: 600,
		},
		Workspace: WorkspaceConfig{Root: ".", ApprovalPolicy: "conservative"},
		SSH:       SSHConfig{Enabled: true, Binary: "ssh"},
		Sessions:  SessionsConfig{Directory: "~/.coder/sessions"},
		Limits: LimitsConfig{
			CommandTimeoutSeconds: 120, MaxOutputBytes: 64 * 1024,
			MaxConcurrentTools: 1, HistoryTokenBudget: 16000, SummaryAfterMessages: 30,
		},
		TUI: TUIConfig{Verbose: true, CompactToolActivity: true},
	}
}

func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".coder", "config.toml"), nil
}

func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return Config{}, err
		}
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	} else if err != nil {
		return Config{}, fmt.Errorf("stat config: %w", err)
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config %q: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if c.Agent.MaxIterations < 1 || c.Agent.MaxIterations > 500 {
		return fmt.Errorf("agent.max_iterations must be between 1 and 500")
	}
	if c.Model.Provider == "" {
		return fmt.Errorf("model.provider is required")
	}
	if c.Model.RequestTimeoutSeconds < 1 || c.Model.RequestTimeoutSeconds > 3600 {
		return fmt.Errorf("model.request_timeout_seconds must be between 1 and 3600")
	}
	switch c.Model.Provider {
	case "lm_studio", "ollama", "openai_compatible":
	default:
		return fmt.Errorf("unsupported model.provider %q", c.Model.Provider)
	}
	if c.Limits.CommandTimeoutSeconds < 1 || c.Limits.MaxOutputBytes < 1024 || c.Limits.MaxConcurrentTools < 1 {
		return fmt.Errorf("execution limits must be positive (max_output_bytes must be at least 1024)")
	}
	if c.Limits.HistoryTokenBudget < 1000 || c.Limits.SummaryAfterMessages < 2 {
		return fmt.Errorf("history limits are too small")
	}
	if c.SSH.Binary == "" {
		return fmt.Errorf("ssh.binary must not be empty")
	}
	if c.Workspace.ApprovalPolicy != "conservative" {
		return fmt.Errorf("workspace.approval_policy must be conservative in this release")
	}
	return nil
}

func ExpandPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	return filepath.Abs(path)
}

func (c Config) CommandTimeout() time.Duration {
	return time.Duration(c.Limits.CommandTimeoutSeconds) * time.Second
}

func WriteDefault(path string) error {
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return toml.NewEncoder(f).Encode(Default())
}

// Save writes configuration atomically with owner-only permissions.
func Save(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if path == "" {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".coder-config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := toml.NewEncoder(tmp).Encode(cfg); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("encode config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}
