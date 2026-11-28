package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigHasNoGlobalExecutionTimeouts(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatalf("Default() config should validate: %v", err)
	}
}

func TestDefaultToolCallBudget(t *testing.T) {
	cfg := Default()
	if cfg.Agent.MaxToolCalls != 30 {
		t.Fatalf("default max tool calls = %d, want 30", cfg.Agent.MaxToolCalls)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() config should validate: %v", err)
	}
}

func TestLoadPreservesDefaultToolCallBudgetWhenOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[agent]
name = "coder"
max_iterations = 20
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Agent.MaxToolCalls != 30 {
		t.Fatalf("loaded max tool calls = %d, want default 30", cfg.Agent.MaxToolCalls)
	}
}

func TestDefaultCommandSafetyPolicy(t *testing.T) {
	cfg := Default()
	if cfg.Workspace.EffectiveApprovalPolicy() != ApprovalPolicyBalanced {
		t.Fatalf("default approval policy = %q, want balanced", cfg.Workspace.EffectiveApprovalPolicy())
	}
	if !cfg.Workspace.AutoApproveSafeCommands {
		t.Fatal("low-risk read-only command auto-approval should be enabled by default")
	}
	if len(cfg.Workspace.AutoApproveCommandAllowlist) != 0 {
		t.Fatalf("default command allowlist = %#v, want empty", cfg.Workspace.AutoApproveCommandAllowlist)
	}
	if !cfg.Workspace.AutoDetectCommandProfiles {
		t.Fatal("automatic command profile detection should be enabled by default")
	}
	if len(cfg.Workspace.AutoApproveCommandProfiles) != 0 {
		t.Fatalf("default explicit command profiles = %#v, want none", cfg.Workspace.AutoApproveCommandProfiles)
	}
}

func TestLoadCommandSafetyPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[workspace]
auto_approve_safe_commands = false
auto_approve_command_allowlist = ["go test ./...", "go vet ./..."]
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Workspace.AutoApproveSafeCommands {
		t.Fatal("auto_approve_safe_commands = true, want false")
	}
	want := []string{"go test ./...", "go vet ./..."}
	if len(cfg.Workspace.AutoApproveCommandAllowlist) != len(want) {
		t.Fatalf("command allowlist = %#v, want %#v", cfg.Workspace.AutoApproveCommandAllowlist, want)
	}
	for index := range want {
		if cfg.Workspace.AutoApproveCommandAllowlist[index] != want[index] {
			t.Fatalf("command allowlist = %#v, want %#v", cfg.Workspace.AutoApproveCommandAllowlist, want)
		}
	}
}

func TestLoadCommandProfileDetectionAndManualOverrides(t *testing.T) {
	for _, tc := range []struct {
		name           string
		value          string
		wantAutoDetect bool
		wantProfiles   []string
	}{
		{name: "auto detect by default", value: "", wantAutoDetect: true},
		{name: "manual profiles override detection", value: `auto_detect_command_profiles = false
auto_approve_command_profiles = ["python"]`, wantProfiles: []string{CommandProfilePython}},
		{name: "manual mode can disable all profiles", value: `auto_detect_command_profiles = false
auto_approve_command_profiles = []`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			contents := "[workspace]\n" + tc.value + "\n"
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if cfg.Workspace.AutoDetectCommandProfiles != tc.wantAutoDetect {
				t.Fatalf("auto detect = %t, want %t", cfg.Workspace.AutoDetectCommandProfiles, tc.wantAutoDetect)
			}
			if len(cfg.Workspace.AutoApproveCommandProfiles) != len(tc.wantProfiles) {
				t.Fatalf("profiles = %#v, want %#v", cfg.Workspace.AutoApproveCommandProfiles, tc.wantProfiles)
			}
			for i := range tc.wantProfiles {
				if cfg.Workspace.AutoApproveCommandProfiles[i] != tc.wantProfiles[i] {
					t.Fatalf("profiles = %#v, want %#v", cfg.Workspace.AutoApproveCommandProfiles, tc.wantProfiles)
				}
			}
		})
	}
}

func TestLoadDefaultsToAutomaticProfilesForExistingConfigs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[workspace]\napproval_policy = \"balanced\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Workspace.AutoDetectCommandProfiles || len(cfg.Workspace.AutoApproveCommandProfiles) != 0 {
		t.Fatalf("existing config defaults = autoDetect:%t profiles:%#v, want auto detection and no pinned profiles", cfg.Workspace.AutoDetectCommandProfiles, cfg.Workspace.AutoApproveCommandProfiles)
	}
}

func TestValidateCommandProfilesRejectUnknownAndDuplicate(t *testing.T) {
	for _, profiles := range [][]string{{"node"}, {"python", "python"}} {
		cfg := Default()
		cfg.Workspace.AutoApproveCommandProfiles = profiles
		if err := cfg.Validate(); err == nil {
			t.Fatalf("Validate() accepted profiles %#v", profiles)
		}
	}
}

func TestValidateCommandAllowlistRejectsInvalidEntries(t *testing.T) {
	for index, command := range []string{"", "  ", "echo ok\nrm -rf /", strings.Repeat("x", 4097)} {
		t.Run(fmt.Sprintf("case-%d", index), func(t *testing.T) {
			cfg := Default()
			cfg.Workspace.AutoApproveCommandAllowlist = []string{command}
			if err := cfg.Validate(); err == nil {
				t.Fatalf("Validate() accepted invalid command allowlist entry %q", command)
			}
		})
	}
}

func TestLoadAutoApproveFileMutationsPermission(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[workspace]
auto_approve_file_mutations = true
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if !cfg.Workspace.AutoApproveFileMutations {
		t.Fatal("auto_approve_file_mutations was not loaded")
	}
}

func TestValidateMaxToolCallBudget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		limit   int
		wantErr bool
	}{
		{name: "minimum", limit: 2},
		{name: "default", limit: 30},
		{name: "maximum", limit: 500},
		{name: "no finalization slot", limit: 1, wantErr: true},
		{name: "above maximum", limit: 501, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Agent.MaxToolCalls = tc.limit
			if err := cfg.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestDefaultPromptCachingPolicy(t *testing.T) {
	cfg := Default()
	if cfg.Model.Caching.Mode != "auto" || cfg.Model.Caching.Retention != "short" {
		t.Fatalf("default prompt caching policy = %+v, want auto/short", cfg.Model.Caching)
	}
}

func TestLoadPreservesDefaultPromptCachingPolicyWhenOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[model]
provider = "openai"
base_url = "https://api.openai.com/v1"
model = "test-model"
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Model.Caching.Mode != "auto" || cfg.Model.Caching.Retention != "short" {
		t.Fatalf("loaded prompt caching policy = %+v, want auto/short", cfg.Model.Caching)
	}
}

func TestValidatePromptCachingPolicy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      string
		retention string
		wantErr   bool
	}{
		{name: "auto short", mode: "auto", retention: "short"},
		{name: "enabled long", mode: "enabled", retention: "long"},
		{name: "disabled short", mode: "disabled", retention: "short"},
		{name: "unknown mode", mode: "automatic", retention: "short", wantErr: true},
		{name: "unknown retention", mode: "auto", retention: "forever", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Model.Caching.Mode = tc.mode
			cfg.Model.Caching.Retention = tc.retention
			if err := cfg.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestDefaultHistoryCompactionPolicy(t *testing.T) {
	cfg := Default()
	if cfg.Model.ContextWindowTokens != 1_050_000 {
		t.Fatalf("default model context window = %d, want 1050000", cfg.Model.ContextWindowTokens)
	}
	if cfg.Model.MaxOutputTokens != 128_000 {
		t.Fatalf("default model output limit = %d, want 128000", cfg.Model.MaxOutputTokens)
	}
	if got := cfg.Model.InputTokenBudget(); got != 922_000 {
		t.Fatalf("default model input budget = %d, want 922000", got)
	}
	if cfg.Limits.HistoryTokenBudget != 922000 {
		t.Fatalf("default history token budget = %d, want 922000", cfg.Limits.HistoryTokenBudget)
	}
	if cfg.Limits.HistoryCompactionTriggerPercent != 85 {
		t.Fatalf("default compaction trigger = %d, want 85", cfg.Limits.HistoryCompactionTriggerPercent)
	}
	if cfg.Limits.HistoryCompactionTargetPercent != 70 {
		t.Fatalf("default compaction target = %d, want 70", cfg.Limits.HistoryCompactionTargetPercent)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() config should validate: %v", err)
	}
}

func TestValidateModelContextAndOutputBudgets(t *testing.T) {
	tests := []struct {
		name          string
		contextWindow int
		maxOutput     int
		history       int
		wantErr       bool
	}{
		{name: "valid Luna budget", contextWindow: 1_050_000, maxOutput: 128_000, history: 922_000},
		{name: "history below input budget", contextWindow: 128_000, maxOutput: 8_000, history: 100_000},
		{name: "history exceeds input budget", contextWindow: 128_000, maxOutput: 8_000, history: 120_001, wantErr: true},
		{name: "output equals context window", contextWindow: 128_000, maxOutput: 128_000, history: 1_000, wantErr: true},
		{name: "zero output limit", contextWindow: 128_000, maxOutput: 0, history: 100_000, wantErr: true},
		{name: "context window too small", contextWindow: 1_999, maxOutput: 999, history: 1_000, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Model.ContextWindowTokens = tc.contextWindow
			cfg.Model.MaxOutputTokens = tc.maxOutput
			cfg.Limits.HistoryTokenBudget = tc.history
			if err := cfg.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tc.wantErr)
			}
		})
	}
}

func TestLoadModelContextSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[model]
context_window_tokens = 200000
max_output_tokens = 16000

[limits]
history_token_budget = 184000
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Model.ContextWindowTokens != 200_000 || cfg.Model.MaxOutputTokens != 16_000 {
		t.Fatalf("loaded model limits = context %d/output %d, want 200000/16000",
			cfg.Model.ContextWindowTokens, cfg.Model.MaxOutputTokens)
	}
	if cfg.Model.InputTokenBudget() != 184_000 || cfg.Limits.HistoryTokenBudget != 184_000 {
		t.Fatalf("loaded input/history budgets = %d/%d, want 184000/184000",
			cfg.Model.InputTokenBudget(), cfg.Limits.HistoryTokenBudget)
	}
}

func TestLoadKeepsDefaultHistoryCompactionPolicyWhenOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[limits]
history_token_budget = 16000
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Limits.HistoryCompactionTriggerPercent != 85 || cfg.Limits.HistoryCompactionTargetPercent != 70 {
		t.Fatalf("loaded compaction policy = %d/%d, want 85/70",
			cfg.Limits.HistoryCompactionTriggerPercent,
			cfg.Limits.HistoryCompactionTargetPercent,
		)
	}
}

func TestValidateHistoryCompactionPercentages(t *testing.T) {
	tests := []struct {
		name    string
		trigger int
		target  int
		wantErr bool
	}{
		{name: "valid defaults", trigger: 85, target: 70},
		{name: "minimum trigger", trigger: 50, target: 10},
		{name: "trigger below minimum", trigger: 49, target: 30, wantErr: true},
		{name: "trigger above maximum", trigger: 96, target: 70, wantErr: true},
		{name: "target below minimum", trigger: 85, target: 9, wantErr: true},
		{name: "target equal trigger", trigger: 85, target: 85, wantErr: true},
		{name: "target above trigger", trigger: 70, target: 80, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Limits.HistoryCompactionTriggerPercent = tc.trigger
			cfg.Limits.HistoryCompactionTargetPercent = tc.target
			if err := cfg.Validate(); (err != nil) != tc.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestLoadIgnoresLegacyGlobalExecutionTimeoutSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[model]
provider = "lm_studio"
base_url = "http://localhost:1234/v1"
model = "test-model"
api_key = "lm-studio"
request_timeout_seconds = 600

[limits]
command_timeout_seconds = 120
max_output_bytes = 65536
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	if _, err := Load(path); err != nil {
		t.Fatalf("Load() should ignore legacy timeout settings: %v", err)
	}
}

func TestDesktopNotificationsAreEnabledByDefault(t *testing.T) {
	cfg := Default()
	if !cfg.TUI.Notifications {
		t.Fatal("desktop notifications should be enabled by default")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[tui]
notifications = false
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.TUI.Notifications {
		t.Fatal("explicit notifications=false setting was ignored")
	}
}

func TestValidateTUITheme(t *testing.T) {
	for _, theme := range []string{"auto", "dark", "light"} {
		cfg := Default()
		cfg.TUI.Theme = theme
		if err := cfg.Validate(); err != nil {
			t.Fatalf("Validate() for theme %q = %v", theme, err)
		}
	}
	cfg := Default()
	cfg.TUI.Theme = "neon"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "tui.theme") {
		t.Fatalf("Validate() error = %v, want tui.theme validation error", err)
	}
}

func TestDefaultWebConfigIsDisabledAndValid(t *testing.T) {
	cfg := Default()
	if cfg.Web.Enabled {
		t.Fatal("web tools should be disabled by default")
	}
	if cfg.Web.Provider != "tavily" || cfg.Web.APIKeyEnv != "TAVILY_API_KEY" {
		t.Fatalf("default web provider configuration = %+v", cfg.Web)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() config should validate: %v", err)
	}
}

func TestValidateWebConfigBounds(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"provider", func(c *Config) { c.Web.Provider = "unknown" }},
		{"api key env", func(c *Config) { c.Web.APIKeyEnv = "BAD-NAME" }},
		{"search depth", func(c *Config) { c.Web.SearchDepth = "deepest" }},
		{"max results", func(c *Config) { c.Web.MaxResults = 11 }},
		{"timeout", func(c *Config) { c.Web.RequestTimeoutSeconds = 121 }},
		{"content bytes", func(c *Config) { c.Web.MaxContentBytes = 512 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("Validate() succeeded, want error")
			}
		})
	}
}

func TestValidateModelAPIKeyEnvironmentName(t *testing.T) {
	cfg := Default()
	cfg.Model.APIKeyEnv = "CODER_OPENAI_KEY_1"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid model.api_key_env rejected: %v", err)
	}
	cfg.Model.APIKeyEnv = "OPENAI-KEY"
	if err := cfg.Validate(); err == nil {
		t.Fatal("invalid model.api_key_env accepted")
	}
}

func TestValidateOpenAIProvider(t *testing.T) {
	cfg := Default()
	cfg.Model.Provider = "openai"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("openai provider rejected: %v", err)
	}
}

func TestPromptCacheDefaultsAndValidation(t *testing.T) {
	cfg := Default()
	if cfg.Model.Caching.Mode != "auto" || cfg.Model.Caching.Retention != "short" {
		t.Fatalf("default model caching config = %+v, want auto/short", cfg.Model.Caching)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate: %v", err)
	}
	cfg.Model.Caching.Mode = "sometimes"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "model.caching.mode") {
		t.Fatalf("invalid caching mode error = %v", err)
	}
	cfg = Default()
	cfg.Model.Caching.Retention = "forever"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "model.caching.retention") {
		t.Fatalf("invalid caching retention error = %v", err)
	}
}

func TestValidateApprovalPolicyProfilesAndLegacyAlias(t *testing.T) {
	for _, policy := range []string{ApprovalPolicyStrict, ApprovalPolicyBalanced, ApprovalPolicyTrusted, "conservative", ""} {
		t.Run(policy, func(t *testing.T) {
			cfg := Default()
			cfg.Workspace.ApprovalPolicy = policy
			if err := cfg.Validate(); err != nil {
				t.Fatalf("Validate() rejected approval policy %q: %v", policy, err)
			}
			if policy == "conservative" && cfg.Workspace.EffectiveApprovalPolicy() != ApprovalPolicyBalanced {
				t.Fatalf("legacy conservative policy normalized to %q, want balanced", cfg.Workspace.EffectiveApprovalPolicy())
			}
		})
	}
	cfg := Default()
	cfg.Workspace.ApprovalPolicy = "permissive"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() accepted unknown approval policy")
	}
}

func TestLoadApprovalPolicyProfiles(t *testing.T) {
	for _, policy := range []string{ApprovalPolicyStrict, ApprovalPolicyBalanced, ApprovalPolicyTrusted, "conservative"} {
		t.Run(policy, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			contents := "[workspace]\napproval_policy = \"" + policy + "\"\n"
			if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			want := policy
			if want == "conservative" {
				want = ApprovalPolicyBalanced
			}
			if got := cfg.Workspace.EffectiveApprovalPolicy(); got != want {
				t.Fatalf("effective policy = %q, want %q", got, want)
			}
		})
	}
}
