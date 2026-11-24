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
