package model

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/config"
)

func TestPreflightAcceptsConfiguredLMStudioModel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q, want /v1/models", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("authorization = %q, want bearer token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"qwen/qwen3.5-9b"},{"id":"other-model"}]}`)
	}))
	defer server.Close()

	cfg := config.ModelConfig{
		Provider: "lm_studio", BaseURL: server.URL + "/v1",
		Model: "qwen/qwen3.5-9b", APIKey: "test-token",
	}
	if err := Preflight(context.Background(), cfg); err != nil {
		t.Fatalf("Preflight() error = %v", err)
	}
}

func TestPreflightExplainsWhenLMStudioHasNoModels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[]}`)
	}))
	defer server.Close()

	cfg := config.ModelConfig{Provider: "lm_studio", BaseURL: server.URL + "/v1", Model: "qwen/qwen3.5-9b"}
	err := Preflight(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "lms load") {
		t.Fatalf("Preflight() error = %v, want actionable model-loading guidance", err)
	}
}

func TestPreflightExplainsWhenConfiguredModelIsUnavailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"data":[{"id":"available-model"}]}`)
	}))
	defer server.Close()

	cfg := config.ModelConfig{Provider: "lm_studio", BaseURL: server.URL + "/v1", Model: "missing-model"}
	err := Preflight(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "available-model") {
		t.Fatalf("Preflight() error = %v, want available model list", err)
	}
}

func TestPreflightSkipsOtherProviders(t *testing.T) {
	cfg := config.ModelConfig{Provider: "openai_compatible", BaseURL: "https://example.invalid/v1", Model: "test"}
	if err := Preflight(context.Background(), cfg); err != nil {
		t.Fatalf("Preflight() for non-LM-Studio provider = %v, want nil", err)
	}
}


func TestPreflightClassifiesRejectedCredentialsWithoutLeakingThem(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "authorization failed: sensitive-token", http.StatusForbidden)
	}))
	defer server.Close()

	err := Preflight(context.Background(), config.ModelConfig{
		Provider: "lm_studio",
		BaseURL:  server.URL + "/v1",
		Model:    "local-model",
		APIKey:   "wrong-secret",
	})
	var preflight *PreflightError
	if !errors.As(err, &preflight) || preflight.Kind != "credentials_invalid" {
		t.Fatalf("Preflight() error = %#v, want credentials_invalid", err)
	}
	if strings.Contains(preflight.Error(), "wrong-secret") || strings.Contains(preflight.Error(), "sensitive-token") {
		t.Fatalf("Preflight() error leaked provider details: %v", preflight)
	}
}
