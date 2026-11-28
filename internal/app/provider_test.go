package app

import (
	"testing"

	"github.com/ubpat16/coder/internal/config"
)

func TestNormalizeProviderKeepsNativeOpenAISeparate(t *testing.T) {
	if got := normalizeProvider("openai"); got != "openai" {
		t.Fatalf("normalizeProvider(openai) = %q, want openai", got)
	}
	if got := normalizeProvider("openai-compatible"); got != "openai_compatible" {
		t.Fatalf("normalizeProvider(openai-compatible) = %q, want openai_compatible", got)
	}
}

func TestApplyProviderDefaultUsesOpenAIEndpoint(t *testing.T) {
	cfg := config.Default()
	cfg.Model.Provider = "openai"
	cfg = applyProviderDefault(cfg)
	if cfg.Model.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("OpenAI base URL = %q, want https://api.openai.com/v1", cfg.Model.BaseURL)
	}
	if err := ensureProviderURL(cfg); err != nil {
		t.Fatalf("ensureProviderURL() error = %v", err)
	}
}

func TestChooseModelAppliesAPIKeyEnvCLIOverride(t *testing.T) {
	cfg := config.Default()
	cfg.Model.APIKey = "old-configured-secret"
	got, err := chooseModel(cfg, Options{
		Provider:  "openai",
		Model:     "gpt-6-luna",
		APIKeyEnv: "  CODER_OPENAI_KEY  ",
	}, nil, "")
	if err != nil {
		t.Fatalf("chooseModel() error = %v", err)
	}
	if got.Model.APIKeyEnv != "CODER_OPENAI_KEY" {
		t.Fatalf("model.api_key_env = %q, want CODER_OPENAI_KEY", got.Model.APIKeyEnv)
	}
	if got.Model.APIKey != "" {
		t.Fatalf("CLI environment-variable override unexpectedly copied a key into config: %q", got.Model.APIKey)
	}
	if got.Model.Provider != "openai" || got.Model.Model != "gpt-6-luna" {
		t.Fatalf("model selection = %s/%s, want openai/gpt-6-luna", got.Model.Provider, got.Model.Model)
	}
}

func TestChooseModelKeepsConfiguredAPIKeyEnvWithoutCLIOverride(t *testing.T) {
	cfg := config.Default()
	cfg.Model.APIKeyEnv = "EXISTING_MODEL_KEY"
	got, err := chooseModel(cfg, Options{Model: "local-test-model"}, nil, "")
	if err != nil {
		t.Fatalf("chooseModel() error = %v", err)
	}
	if got.Model.APIKeyEnv != "EXISTING_MODEL_KEY" {
		t.Fatalf("model.api_key_env = %q, want configured value", got.Model.APIKeyEnv)
	}
}
