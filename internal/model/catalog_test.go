package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/config"
)

func TestDiscoverProviderModelsReturnsBoundedSafeModelList(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q, want /v1/models", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"z-model"},{"id":"a-model"},{"id":"a-model"},{"id":""},{"id":"line\nfeed"},{"id":"`+strings.Repeat("x", maxModelIDBytes+1)+`"}]}`)
	}))
	defer server.Close()

	current := config.ModelConfig{
		Provider: "lm_studio",
		BaseURL:  server.URL + "/v1",
		Model:    "a-model",
	}
	providers := DiscoverProviderModels(context.Background(), current, 500*time.Millisecond)
	var local ProviderModelAvailability
	for _, provider := range providers {
		if provider.Provider == "lm_studio" {
			local = provider
			break
		}
	}
	if local.Status != "available" {
		t.Fatalf("LM Studio status = %q, want available (%s)", local.Status, local.Message)
	}
	if !local.DiscoverySupported {
		t.Fatal("LM Studio discovery should be supported")
	}
	if got := strings.Join(local.Models, ","); got != "a-model,z-model" {
		t.Fatalf("discovered models = %q, want sorted unique safe IDs", got)
	}
}

func TestDiscoverProviderModelsRequiresOpenAICredentialsWithoutLeakingThem(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	providers := DiscoverProviderModels(context.Background(), config.ModelConfig{
		Provider: "openai",
		BaseURL:  "https://api.openai.com/v1",
		Model:    "gpt-test",
	}, 100*time.Millisecond)

	var openai ProviderModelAvailability
	for _, provider := range providers {
		if provider.Provider == "openai" {
			openai = provider
			break
		}
	}
	if openai.Status != "credentials_required" {
		t.Fatalf("OpenAI status = %q, want credentials_required", openai.Status)
	}
	encoded, err := json.Marshal(openai)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "OPENAI_API_KEY=") || strings.Contains(string(encoded), "secret") {
		t.Fatalf("provider projection leaked credential details: %s", encoded)
	}
}

func TestDiscoverProviderModelsUsesOpenAIKeyOnlyForConfiguredOpenAIEndpoint(t *testing.T) {
	const secret = "catalog-test-secret"
	t.Setenv("OPENAI_API_KEY", secret)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("authorization = %q, want configured bearer credential", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"gpt-test"}]}`)
	}))
	defer server.Close()

	providers := DiscoverProviderModels(context.Background(), config.ModelConfig{
		Provider: "openai",
		BaseURL:  server.URL + "/v1",
		Model:    "gpt-test",
	}, 500*time.Millisecond)

	var openai ProviderModelAvailability
	for _, provider := range providers {
		if provider.Provider == "openai" {
			openai = provider
			break
		}
	}
	if openai.Status != "available" || len(openai.Models) != 1 || openai.Models[0] != "gpt-test" {
		t.Fatalf("OpenAI availability = %#v", openai)
	}
	encoded, err := json.Marshal(openai)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("provider projection leaked API key: %s", encoded)
	}
}

func TestDiscoverProviderModelsMarksRejectedCredentials(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "authorization failed: sensitive-token", http.StatusUnauthorized)
	}))
	defer server.Close()

	providers := DiscoverProviderModels(context.Background(), config.ModelConfig{
		Provider: "lm_studio",
		BaseURL:  server.URL + "/v1",
		Model:    "local-model",
		APIKey:   "wrong-secret",
	}, 500*time.Millisecond)

	for _, provider := range providers {
		if provider.Provider != "lm_studio" {
			continue
		}
		if provider.Status != "credentials_invalid" {
			t.Fatalf("LM Studio status = %q, want credentials_invalid", provider.Status)
		}
		encoded, err := json.Marshal(provider)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "wrong-secret") || strings.Contains(string(encoded), "sensitive-token") {
			t.Fatalf("provider status leaked secret or raw response: %s", encoded)
		}
		return
	}
	t.Fatal("LM Studio provider was not returned")
}

func TestCustomOpenAICompatibleProviderDoesNotProbeUnverifiedDiscoveryEndpoint(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "")
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		_, _ = fmt.Fprint(w, `{"data":[{"id":"should-not-be-read"}]}`)
	}))
	defer server.Close()

	providers := DiscoverProviderModels(context.Background(), config.ModelConfig{
		Provider: "openai_compatible",
		BaseURL:  server.URL + "/v1",
		Model:    "configured-model",
	}, 500*time.Millisecond)

	var compatible ProviderModelAvailability
	for _, provider := range providers {
		if provider.Provider == "openai_compatible" {
			compatible = provider
			break
		}
	}
	if called {
		t.Fatal("custom OpenAI-compatible endpoint was probed despite unsupported discovery semantics")
	}
	if compatible.Status != "unsupported" || compatible.DiscoverySupported {
		t.Fatalf("custom endpoint status = %#v, want unsupported discovery", compatible)
	}
	if len(compatible.Models) != 1 || compatible.Models[0] != "configured-model" {
		t.Fatalf("configured model projection = %#v", compatible.Models)
	}
}

func TestSafeBaseURLRemovesCredentialsQueryAndFragment(t *testing.T) {
	got := SafeBaseURL("https://user:secret@example.test/v1?token=sensitive#fragment")
	if got != "https://example.test/v1" {
		t.Fatalf("SafeBaseURL() = %q, want sanitized endpoint", got)
	}
}

func TestHasConfiguredCredentialOnlyReportsPresence(t *testing.T) {
	t.Setenv("CODER_MODEL_TEST_KEY", "test-secret")
	if !HasConfiguredCredential(config.ModelConfig{APIKeyEnv: "CODER_MODEL_TEST_KEY"}) {
		t.Fatal("configured environment credential was not detected")
	}
	if HasConfiguredCredential(config.ModelConfig{Provider: "lm_studio", APIKeyEnv: "CODER_MODEL_TEST_MISSING"}) {
		t.Fatal("unset environment variable was reported as a configured credential")
	}
}
