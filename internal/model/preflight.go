package model

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ubpat16/coder/internal/config"
)

const modelPreflightTimeout = 2 * time.Second

type PreflightError struct {
	Kind    string
	Message string
	Cause   error
}

func (e *PreflightError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *PreflightError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Preflight verifies configured models only for providers whose model-list
// endpoint is part of the supported provider contract. Custom OpenAI-compatible
// endpoints are not probed because their discovery semantics are not guaranteed.
func Preflight(ctx context.Context, cfg config.ModelConfig) error {
	provider := strings.TrimSpace(cfg.Provider)
	if provider != "lm_studio" && provider != "ollama" && provider != "openai" {
		return nil
	}

	modelID := strings.TrimSpace(cfg.Model)
	if modelID == "" {
		return &PreflightError{Kind: "invalid_model", Message: "no model is configured"}
	}

	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		switch provider {
		case "lm_studio":
			baseURL = defaultLMStudioURL
		case "ollama":
			baseURL = defaultOllamaURL
		case "openai":
			baseURL = defaultOpenAIURL
		}
	}

	apiKey := strings.TrimSpace(cfg.APIKey)
	if provider == "openai" {
		var err error
		apiKey, err = resolveAPIKey(cfg)
		if err != nil {
			return &PreflightError{
				Kind:    "credentials_required",
				Message: "OpenAI credentials are not configured. Set OPENAI_API_KEY or configure model.api_key_env.",
				Cause:   err,
			}
		}
	}

	client := &http.Client{Timeout: modelPreflightTimeout}
	ids, err := listModelsWithAPIKey(ctx, client, baseURL, apiKey)
	if err != nil {
		message := fmt.Sprintf("cannot verify the configured %s model at %s: %s", providerLabel(provider), safeBaseURL(baseURL), providerServerGuidance(provider))
		kind := "unavailable"
		if strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403") {
			kind = "credentials_invalid"
			message = fmt.Sprintf("%s rejected the configured credentials. Check the configured API key or environment-variable reference.", providerLabel(provider))
		}
		return &PreflightError{Kind: kind, Message: message, Cause: err}
	}
	if len(ids) == 0 {
		return &PreflightError{
			Kind:    "model_not_found",
			Message: fmt.Sprintf("%s reports no models available at %s. %s", providerLabel(provider), safeBaseURL(baseURL), noModelsGuidance(provider, modelID)),
		}
	}
	for _, id := range ids {
		if strings.EqualFold(strings.TrimSpace(id), modelID) {
			return nil
		}
	}

	available := strings.Join(normalizeModelIDs(ids), ", ")
	if len(available) > 400 {
		available = available[:400] + "…"
	}
	return &PreflightError{
		Kind:    "model_not_found",
		Message: fmt.Sprintf("configured %s model %q is not available (available models: %s)", providerLabel(provider), modelID, available),
	}
}

func providerLabel(provider string) string {
	switch provider {
	case "lm_studio":
		return "LM Studio"
	case "ollama":
		return "Ollama"
	case "openai":
		return "OpenAI"
	default:
		return "provider"
	}
}

func providerServerGuidance(provider string) string {
	switch provider {
	case "lm_studio":
		return "make sure the local server is running with `lms server start`"
	case "ollama":
		return "make sure the Ollama server is running"
	default:
		return "check the configured endpoint and network connection"
	}
}

func noModelsGuidance(provider, modelID string) string {
	switch provider {
	case "lm_studio":
		return fmt.Sprintf("Load %q in LM Studio or run `lms load %s`, then retry.", modelID, modelID)
	case "ollama":
		return fmt.Sprintf("Pull the selected model with `ollama pull %s`, then retry.", modelID)
	default:
		return "Check the model ID and the provider account's available models."
	}
}
