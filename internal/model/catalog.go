package model

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ubpat16/coder/internal/config"
)

type ProviderModelAvailability struct {
	Provider           string
	Label              string
	BaseURL            string
	DiscoverySupported bool
	Status             string
	Models             []string
	Message            string
}

type providerDefinition struct {
	id        string
	label     string
	baseURL   string
	discovery bool
}

const (
	defaultLMStudioURL  = "http://localhost:1234/v1"
	defaultOllamaURL    = "http://localhost:11434/v1"
	defaultOpenAIURL    = "https://api.openai.com/v1"
	maxDiscoveredModels = 200
	maxModelIDBytes     = 256
)

// DefaultBaseURL returns the built-in endpoint for a first-party provider.
// A custom OpenAI-compatible endpoint must be supplied explicitly.
func DefaultBaseURL(provider string) string {
	switch provider {
	case "lm_studio":
		return defaultLMStudioURL
	case "ollama":
		return defaultOllamaURL
	case "openai":
		return defaultOpenAIURL
	default:
		return ""
	}
}

func defaultProviderDefinitions() []providerDefinition {
	return []providerDefinition{
		{id: "lm_studio", label: "LM Studio", baseURL: defaultLMStudioURL, discovery: true},
		{id: "ollama", label: "Ollama", baseURL: defaultOllamaURL, discovery: true},
		{id: "openai", label: "OpenAI", baseURL: defaultOpenAIURL, discovery: true},
		{id: "openai_compatible", label: "OpenAI-compatible", discovery: false},
	}
}

// DiscoverProviderModels queries only providers with a known OpenAI-compatible
// model-list contract. Each request is bounded and runs independently so one
// unreachable local provider does not delay the rest. Custom compatible
// endpoints are listed as configured-only because their discovery behavior is
// not guaranteed by the provider contract.
func DiscoverProviderModels(ctx context.Context, current config.ModelConfig, timeout time.Duration) []ProviderModelAvailability {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}

	definitions := defaultProviderDefinitions()
	results := make([]ProviderModelAvailability, len(definitions))
	var wait sync.WaitGroup
	for index, definition := range definitions {
		index, definition := index, definition
		wait.Add(1)
		go func() {
			defer wait.Done()
			results[index] = discoverOneProvider(ctx, current, definition, timeout)
		}()
	}
	wait.Wait()
	return results
}

func discoverOneProvider(
	parent context.Context,
	current config.ModelConfig,
	definition providerDefinition,
	timeout time.Duration,
) ProviderModelAvailability {
	baseURL := definition.baseURL
	isCurrent := current.Provider == definition.id
	if isCurrent && strings.TrimSpace(current.BaseURL) != "" {
		baseURL = strings.TrimSpace(current.BaseURL)
	}

	result := ProviderModelAvailability{
		Provider:           definition.id,
		Label:              definition.label,
		BaseURL:            safeBaseURL(baseURL),
		DiscoverySupported: definition.discovery,
		Status:             "unsupported",
	}
	if !definition.discovery {
		if isCurrent && strings.TrimSpace(current.Model) != "" {
			result.Models = []string{strings.TrimSpace(current.Model)}
		}
		result.Message = "Model discovery is not guaranteed for custom OpenAI-compatible endpoints. Enter a model ID supported by the configured server."
		return result
	}

	apiKey := ""
	if definition.id == "openai" {
		credentialConfig := config.ModelConfig{
			Provider:  "openai",
			APIKeyEnv: "OPENAI_API_KEY",
		}
		if isCurrent {
			credentialConfig.APIKey = current.APIKey
			credentialConfig.APIKeyEnv = current.APIKeyEnv
		}
		resolved, err := resolveAPIKey(credentialConfig)
		if err != nil {
			result.Status = "credentials_required"
			result.Message = "OpenAI model discovery requires OPENAI_API_KEY or a configured model.api_key_env reference."
			return result
		}
		apiKey = resolved
	} else if isCurrent {
		// Use the same credential resolution as the active agent for the
		// currently configured local provider. Other providers are not sent
		// credentials that were configured for this endpoint.
		resolved, err := resolveAPIKey(current)
		if err == nil {
			apiKey = resolved
		}
	}

	requestCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	ids, err := listModelsWithAPIKey(requestCtx, &http.Client{Timeout: timeout}, baseURL, apiKey)
	if err != nil {
		if strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403") {
			result.Status = "credentials_invalid"
			result.Message = "The provider rejected the configured credentials. Check the API key or environment-variable reference."
		} else {
			result.Status = "unavailable"
			result.Message = "Could not retrieve the provider model list. Check that the server is running and the endpoint is correct."
		}
		return result
	}

	result.Status = "available"
	result.Models = normalizeModelIDs(ids)
	if len(result.Models) == 0 {
		result.Message = "The provider responded successfully but did not report any models."
	}
	return result
}

func normalizeModelIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	result := make([]string, 0, min(len(ids), maxDiscoveredModels))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > maxModelIDBytes || strings.IndexFunc(id, func(r rune) bool {
			return r < 0x20 || r == 0x7f
		}) >= 0 {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		result = append(result, id)
		if len(result) == maxDiscoveredModels {
			break
		}
	}
	sort.Strings(result)
	return result
}

// SafeBaseURL strips URL user-info, query strings and fragments before a
// configured endpoint is projected to a desktop host.
func safeBaseURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/")
}

// SafeBaseURL removes URL user-info, query strings and fragments before an
// endpoint is returned to a desktop host.
func SafeBaseURL(value string) string {
	return safeBaseURL(value)
}

// HasConfiguredCredential reports only whether a credential is available. It
// never returns the credential or the referenced environment variable value.
func HasConfiguredCredential(cfg config.ModelConfig) bool {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if cfg.Provider == "openai" && apiKey == "lm-studio" {
		apiKey = ""
	}
	if apiKey != "" {
		return true
	}
	envName := strings.TrimSpace(cfg.APIKeyEnv)
	if envName == "" && cfg.Provider == "openai" {
		envName = "OPENAI_API_KEY"
	}
	return envName != "" && strings.TrimSpace(os.Getenv(envName)) != ""
}
