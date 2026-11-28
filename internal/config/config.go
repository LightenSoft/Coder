package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	AppName = "coder"

	ApprovalPolicyStrict   = "strict"
	ApprovalPolicyBalanced = "balanced"
	ApprovalPolicyTrusted  = "trusted"
	CommandProfilePython   = "python"
)

type Config struct {
	Agent     AgentConfig     `toml:"agent"`
	Model     ModelConfig     `toml:"model"`
	Workspace WorkspaceConfig `toml:"workspace"`
	SSH       SSHConfig       `toml:"ssh"`
	Sessions  SessionsConfig  `toml:"sessions"`
	Limits    LimitsConfig    `toml:"limits"`
	TUI       TUIConfig       `toml:"tui"`
	Web       WebConfig       `toml:"web"`
}

type AgentConfig struct {
	Name          string `toml:"name"`
	MaxIterations int    `toml:"max_iterations"`
	MaxToolCalls  int    `toml:"max_tool_calls"`
	Planning      string `toml:"planning"`
}

type ModelConfig struct {
	Provider            string             `toml:"provider"`
	BaseURL             string             `toml:"base_url"`
	Model               string             `toml:"model"`
	ContextWindowTokens int                `toml:"context_window_tokens"`
	MaxOutputTokens     int                `toml:"max_output_tokens"`
	APIKey              string             `toml:"api_key"`
	APIKeyEnv           string             `toml:"api_key_env"`
	NoCharge            bool               `toml:"no_charge"`
	Caching             ModelCachingConfig `toml:"caching"`
}

// InputTokenBudget returns the portion of the model context left for the
// prompt after reserving the configured maximum output tokens.
func (c ModelConfig) InputTokenBudget() int {
	return c.ContextWindowTokens - c.MaxOutputTokens
}

// ModelCachingConfig controls provider-managed prompt caching. Auto enables
// caching only for endpoints whose behavior Coder knows how to configure.
type ModelCachingConfig struct {
	Mode      string `toml:"mode"`
	Retention string `toml:"retention"`
}

type WorkspaceConfig struct {
	Root                     string `toml:"root"`
	ApprovalPolicy           string `toml:"approval_policy"`
	AutoApproveFileMutations bool   `toml:"auto_approve_file_mutations"`
	// AutoApproveSafeCommands is a legacy compatibility setting. It only
	// controls the low-risk auto-approval subset in the balanced policy.
	AutoApproveSafeCommands     bool     `toml:"auto_approve_safe_commands"`
	AutoApproveCommandAllowlist []string `toml:"auto_approve_command_allowlist"`
	AutoDetectCommandProfiles   bool     `toml:"auto_detect_command_profiles"`
	// AutoApproveCommandProfiles is the manual profile list used when
	// AutoDetectCommandProfiles is false.
	AutoApproveCommandProfiles []string `toml:"auto_approve_command_profiles"`
}

// EffectiveApprovalPolicy canonicalizes the pre-profile conservative value
// retained for existing user configuration files.
func (c WorkspaceConfig) EffectiveApprovalPolicy() string {
	switch strings.ToLower(strings.TrimSpace(c.ApprovalPolicy)) {
	case "", ApprovalPolicyBalanced, "conservative":
		return ApprovalPolicyBalanced
	case ApprovalPolicyStrict:
		return ApprovalPolicyStrict
	case ApprovalPolicyTrusted:
		return ApprovalPolicyTrusted
	default:
		return strings.ToLower(strings.TrimSpace(c.ApprovalPolicy))
	}
}

type SSHConfig struct {
	Enabled bool   `toml:"enabled"`
	Binary  string `toml:"binary"`
}

type SessionsConfig struct {
	Directory string `toml:"directory"`
}

type LimitsConfig struct {
	MaxOutputBytes                  int `toml:"max_output_bytes"`
	MaxConcurrentTools              int `toml:"max_concurrent_tools"`
	HistoryTokenBudget              int `toml:"history_token_budget"`
	HistoryCompactionTriggerPercent int `toml:"history_compaction_trigger_percent"`
	HistoryCompactionTargetPercent  int `toml:"history_compaction_target_percent"`
	SummaryAfterMessages            int `toml:"summary_after_messages"`
}

type TUIConfig struct {
	Verbose             bool   `toml:"verbose"`
	CompactToolActivity bool   `toml:"compact_tool_activity"`
	Notifications       bool   `toml:"notifications"`
	Theme               string `toml:"theme"`
}

type WebConfig struct {
	Enabled               bool   `toml:"enabled"`
	Provider              string `toml:"provider"`
	APIKeyEnv             string `toml:"api_key_env"`
	SearchDepth           string `toml:"search_depth"`
	MaxResults            int    `toml:"max_results"`
	RequestTimeoutSeconds int    `toml:"request_timeout_seconds"`
	MaxContentBytes       int    `toml:"max_content_bytes"`
}

func Default() Config {
	return Config{
		Agent: AgentConfig{Name: "coder", MaxIterations: 30, MaxToolCalls: 30, Planning: "automatic"},
		Model: ModelConfig{
			Provider:            "lm_studio",
			BaseURL:             "http://localhost:1234/v1",
			ContextWindowTokens: 1_050_000,
			MaxOutputTokens:     128_000,
			APIKey:              "",
			APIKeyEnv:           "OPENAI_API_KEY",
			Caching:             ModelCachingConfig{Mode: "auto", Retention: "short"},
		},
		Workspace: WorkspaceConfig{
			Root: ".", ApprovalPolicy: ApprovalPolicyBalanced, AutoApproveSafeCommands: true,
			AutoDetectCommandProfiles: true,
		},
		SSH:      SSHConfig{Enabled: true, Binary: "ssh"},
		Sessions: SessionsConfig{Directory: "~/.coder/sessions"},
		Limits: LimitsConfig{
			MaxOutputBytes:                  64 * 1024,
			MaxConcurrentTools:              1,
			HistoryTokenBudget:              922000,
			HistoryCompactionTriggerPercent: 85,
			HistoryCompactionTargetPercent:  70,
			SummaryAfterMessages:            30,
		},
		TUI: TUIConfig{Verbose: true, CompactToolActivity: true, Notifications: true, Theme: "auto"},
		Web: WebConfig{
			Enabled: false, Provider: "tavily", APIKeyEnv: "TAVILY_API_KEY",
			SearchDepth: "basic", MaxResults: 5, RequestTimeoutSeconds: 30,
			MaxContentBytes: 32 * 1024,
		},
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
	if c.Agent.MaxToolCalls < 2 || c.Agent.MaxToolCalls > 500 {
		return fmt.Errorf("agent.max_tool_calls must be between 2 and 500 (one call is reserved for coder_finish)")
	}
	if c.Model.Provider == "" {
		return fmt.Errorf("model.provider is required")
	}
	if c.Model.ContextWindowTokens < 2_000 {
		return fmt.Errorf("model.context_window_tokens must be at least 2000")
	}
	if c.Model.MaxOutputTokens < 1 || c.Model.MaxOutputTokens >= c.Model.ContextWindowTokens {
		return fmt.Errorf("model.max_output_tokens must be positive and smaller than model.context_window_tokens")
	}
	if c.Model.APIKeyEnv != "" && !validEnvName(c.Model.APIKeyEnv) {
		return fmt.Errorf("model.api_key_env must be a valid environment variable name")
	}
	if c.Model.Caching.Mode != "auto" && c.Model.Caching.Mode != "enabled" && c.Model.Caching.Mode != "disabled" {
		return fmt.Errorf("model.caching.mode must be auto, enabled, or disabled")
	}
	if c.Model.Caching.Retention != "short" && c.Model.Caching.Retention != "long" {
		return fmt.Errorf("model.caching.retention must be short or long")
	}
	switch c.Model.Provider {
	case "lm_studio", "ollama", "openai", "openai_compatible":
	default:
		return fmt.Errorf("unsupported model.provider %q", c.Model.Provider)
	}
	if c.Limits.MaxOutputBytes < 1024 || c.Limits.MaxConcurrentTools < 1 {
		return fmt.Errorf("execution limits must be positive (max_output_bytes must be at least 1024)")
	}
	if c.Limits.HistoryTokenBudget < 1000 || c.Limits.SummaryAfterMessages < 2 {
		return fmt.Errorf("history limits are too small")
	}
	if c.Limits.HistoryTokenBudget > c.Model.InputTokenBudget() {
		return fmt.Errorf("limits.history_token_budget (%d) exceeds the model input budget (%d = context window %d - max output %d)",
			c.Limits.HistoryTokenBudget,
			c.Model.InputTokenBudget(),
			c.Model.ContextWindowTokens,
			c.Model.MaxOutputTokens,
		)
	}
	if c.Limits.HistoryCompactionTriggerPercent < 50 || c.Limits.HistoryCompactionTriggerPercent > 95 {
		return fmt.Errorf("limits.history_compaction_trigger_percent must be between 50 and 95")
	}
	if c.Limits.HistoryCompactionTargetPercent < 10 || c.Limits.HistoryCompactionTargetPercent >= c.Limits.HistoryCompactionTriggerPercent {
		return fmt.Errorf("limits.history_compaction_target_percent must be at least 10 and lower than history_compaction_trigger_percent")
	}
	if c.Web.Provider != "tavily" {
		return fmt.Errorf("web.provider must be tavily in this release")
	}
	if !validEnvName(c.Web.APIKeyEnv) {
		return fmt.Errorf("web.api_key_env must be a valid environment variable name")
	}
	if c.Web.SearchDepth != "basic" && c.Web.SearchDepth != "advanced" && c.Web.SearchDepth != "fast" && c.Web.SearchDepth != "ultra-fast" {
		return fmt.Errorf("web.search_depth must be basic, advanced, fast, or ultra-fast")
	}
	if c.Web.MaxResults < 1 || c.Web.MaxResults > 10 {
		return fmt.Errorf("web.max_results must be between 1 and 10")
	}
	if c.Web.RequestTimeoutSeconds < 1 || c.Web.RequestTimeoutSeconds > 120 {
		return fmt.Errorf("web.request_timeout_seconds must be between 1 and 120")
	}
	if c.Web.MaxContentBytes < 1024 || c.Web.MaxContentBytes > 256*1024 {
		return fmt.Errorf("web.max_content_bytes must be between 1024 and 262144")
	}
	if c.SSH.Binary == "" {
		return fmt.Errorf("ssh.binary must not be empty")
	}
	switch strings.ToLower(strings.TrimSpace(c.Workspace.ApprovalPolicy)) {
	case "", ApprovalPolicyStrict, ApprovalPolicyBalanced, ApprovalPolicyTrusted, "conservative":
		// "conservative" is a backward-compatible alias for "balanced".
	default:
		return fmt.Errorf("workspace.approval_policy must be strict, balanced, or trusted (conservative is a legacy alias)")
	}
	for index, command := range c.Workspace.AutoApproveCommandAllowlist {
		if strings.TrimSpace(command) == "" || strings.ContainsAny(command, "\r\n\x00") || len(command) > 4096 {
			return fmt.Errorf("workspace.auto_approve_command_allowlist[%d] must be a non-empty single-line command no longer than 4096 bytes", index)
		}
	}
	seenProfiles := make(map[string]bool, len(c.Workspace.AutoApproveCommandProfiles))
	for index, profile := range c.Workspace.AutoApproveCommandProfiles {
		profile = strings.ToLower(strings.TrimSpace(profile))
		if profile != CommandProfilePython {
			return fmt.Errorf("workspace.auto_approve_command_profiles[%d] must be one of: %s", index, CommandProfilePython)
		}
		if seenProfiles[profile] {
			return fmt.Errorf("workspace.auto_approve_command_profiles contains duplicate profile %q", profile)
		}
		seenProfiles[profile] = true
	}
	if c.TUI.Theme != "auto" && c.TUI.Theme != "dark" && c.TUI.Theme != "light" {
		return fmt.Errorf("tui.theme must be auto, dark, or light")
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

func validEnvName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
