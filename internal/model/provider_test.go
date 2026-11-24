package model

import (
	"net/http"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/config"
)

func TestModelHTTPClientHasNoGenerationTimeouts(t *testing.T) {
	client := newModelHTTPClient()
	if client.Timeout != 0 {
		t.Fatalf("HTTP client timeout = %s, want no total request timeout", client.Timeout)
	}
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("HTTP transport type = %T, want *http.Transport", client.Transport)
	}
	if transport.ResponseHeaderTimeout != 0 {
		t.Fatalf("response header timeout = %s, want no response-header deadline", transport.ResponseHeaderTimeout)
	}
}

func TestResolveAPIKeyUsesConfiguredEnvironmentVariable(t *testing.T) {
	t.Setenv("CODER_TEST_OPENAI_KEY", "  test-secret  ")
	key, err := resolveAPIKey(config.ModelConfig{Provider: "openai", APIKeyEnv: "CODER_TEST_OPENAI_KEY"})
	if err != nil {
		t.Fatalf("resolveAPIKey() error = %v", err)
	}
	if key != "test-secret" {
		t.Fatalf("resolveAPIKey() = %q, want trimmed environment value", key)
	}
}

func TestResolveAPIKeyIgnoresLocalPlaceholderForOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-openai-secret")
	key, err := resolveAPIKey(config.ModelConfig{Provider: "openai", APIKey: "lm-studio"})
	if err != nil {
		t.Fatalf("resolveAPIKey() error = %v", err)
	}
	if key != "test-openai-secret" {
		t.Fatalf("resolveAPIKey() = %q, want environment key", key)
	}
}

func TestResolveAPIKeyRequiresOpenAIKey(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	_, err := resolveAPIKey(config.ModelConfig{Provider: "openai"})
	if err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("resolveAPIKey() error = %v, want missing-key guidance", err)
	}
}

func TestResolveAPIKeyUsesLocalFallback(t *testing.T) {
	key, err := resolveAPIKey(config.ModelConfig{Provider: "lm_studio"})
	if err != nil {
		t.Fatalf("resolveAPIKey() error = %v", err)
	}
	if key != "coder-local" {
		t.Fatalf("resolveAPIKey() = %q, want coder-local", key)
	}
}

func TestConnectPreservesExplicitNoChargeSetting(t *testing.T) {
	model, err := Connect(config.ModelConfig{
		Provider: "openai_compatible",
		BaseURL:  "http://192.168.1.20:8000/v1",
		Model:    "local-model",
		NoCharge: true,
	})
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	reliable, ok := model.(*reliableStreamingModel)
	if !ok {
		t.Fatalf("connected model type = %T, want *reliableStreamingModel", model)
	}
	if !reliable.capture.NoCharge {
		t.Fatal("explicit no_charge setting was not passed to request usage capture")
	}
}

func TestConnectDoesNotApplyCompatibleNoChargeOverrideToOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-openai-key")
	model, err := Connect(config.ModelConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-test",
		NoCharge: true,
	})
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	reliable, ok := model.(*reliableStreamingModel)
	if !ok {
		t.Fatalf("connected model type = %T, want *reliableStreamingModel", model)
	}
	if reliable.capture.NoCharge {
		t.Fatal("custom-endpoint no_charge override was incorrectly applied to OpenAI")
	}
}

func TestConnectDoesNotAssumeOpenAICompatibleEndpointIsFree(t *testing.T) {
	model, err := Connect(config.ModelConfig{
		Provider: "openai_compatible",
		BaseURL:  "http://localhost:8000/v1",
		Model:    "local-proxy",
	})
	if err != nil {
		t.Fatalf("Connect() error = %v", err)
	}
	reliable, ok := model.(*reliableStreamingModel)
	if !ok {
		t.Fatalf("connected model type = %T, want *reliableStreamingModel", model)
	}
	if reliable.capture.NoCharge {
		t.Fatal("OpenAI-compatible endpoint was incorrectly assumed to be free")
	}
}
