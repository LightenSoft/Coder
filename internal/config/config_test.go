package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultModelRequestTimeout(t *testing.T) {
	cfg := Default()
	if cfg.Model.RequestTimeoutSeconds != 600 {
		t.Fatalf("default model request timeout = %d, want 600", cfg.Model.RequestTimeoutSeconds)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default() config should validate: %v", err)
	}
}

func TestLoadKeepsDefaultModelRequestTimeoutWhenOmitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	contents := `[model]
provider = "lm_studio"
base_url = "http://localhost:1234/v1"
model = "test-model"
api_key = "lm-studio"
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Model.RequestTimeoutSeconds != 600 {
		t.Fatalf("loaded model request timeout = %d, want inherited default 600", cfg.Model.RequestTimeoutSeconds)
	}
}

func TestValidateModelRequestTimeoutBounds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seconds int
		wantErr bool
	}{
		{name: "minimum", seconds: 1},
		{name: "maximum", seconds: 3600},
		{name: "zero", seconds: 0, wantErr: true},
		{name: "negative", seconds: -1, wantErr: true},
		{name: "too large", seconds: 3601, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			cfg.Model.RequestTimeoutSeconds = tc.seconds
			err := cfg.Validate()
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "model.request_timeout_seconds") {
					t.Fatalf("Validate() error = %v, want model request timeout validation error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
		})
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
