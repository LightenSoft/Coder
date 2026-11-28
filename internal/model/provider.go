package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/openai/openai-go/option"
	agentic "github.com/regularkevvv/agentic"
	"github.com/regularkevvv/agentic/provider/openai"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/usage"
)

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

type ModelInfo struct {
	Provider string
	BaseURL  string
	ID       string
}

func (m ModelInfo) Label() string { return fmt.Sprintf("%s · %s", m.Provider, m.ID) }

func DiscoverLocal(ctx context.Context, timeout time.Duration) []ModelInfo {
	candidates := []ModelInfo{
		{Provider: "lm_studio", BaseURL: "http://localhost:1234/v1"},
		{Provider: "ollama", BaseURL: "http://localhost:11434/v1"},
	}
	var found []ModelInfo
	client := &http.Client{Timeout: timeout}
	for _, candidate := range candidates {
		ids, err := listModels(ctx, client, candidate.BaseURL)
		if err != nil {
			continue
		}
		for _, id := range ids {
			found = append(found, ModelInfo{Provider: candidate.Provider, BaseURL: candidate.BaseURL, ID: id})
		}
	}
	return found
}

func DiscoverEndpoint(ctx context.Context, baseURL string, timeout time.Duration) ([]string, error) {
	return listModels(ctx, &http.Client{Timeout: timeout}, baseURL)
}

func listModels(ctx context.Context, client *http.Client, baseURL string) ([]string, error) {
	return listModelsWithAPIKey(ctx, client, baseURL, "")
}

func listModelsWithAPIKey(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]string, error) {
	parsed, err := url.Parse(strings.TrimRight(baseURL, "/") + "/models")
	if err != nil {
		return nil, fmt.Errorf("invalid model endpoint: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("model endpoint must use HTTP or HTTPS")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	if apiKey = strings.TrimSpace(apiKey); apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("model discovery returned %s", resp.Status)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode model list: %w", err)
	}
	ids := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		if strings.TrimSpace(item.ID) != "" {
			ids = append(ids, item.ID)
		}
	}
	return ids, nil
}

func resolveAPIKey(cfg config.ModelConfig) (string, error) {
	key := strings.TrimSpace(cfg.APIKey)
	// The shipped local default is a placeholder, not a real credential.
	// Do not let it shadow OPENAI_API_KEY when users only change the provider.
	if cfg.Provider == "openai" && key == "lm-studio" {
		key = ""
	}
	if key == "" {
		envName := strings.TrimSpace(cfg.APIKeyEnv)
		if envName == "" && cfg.Provider == "openai" {
			envName = "OPENAI_API_KEY"
		}
		if envName != "" {
			key = strings.TrimSpace(os.Getenv(envName))
		}
	}
	if cfg.Provider == "openai" && key == "" {
		return "", fmt.Errorf("OpenAI API key is missing; set %s or model.api_key in ~/.coder/config.toml", firstNonEmpty(strings.TrimSpace(cfg.APIKeyEnv), "OPENAI_API_KEY"))
	}
	if key == "" {
		key = "coder-local"
	}
	return key, nil
}

func Connect(cfg config.ModelConfig, captures ...usage.Capture) (agentic.Model, error) {
	var capture usage.Capture
	if len(captures) > 0 {
		capture = captures[0]
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("model.model must be selected")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" && cfg.Provider == "openai" {
		base = "https://api.openai.com/v1"
	}
	if base == "" {
		return nil, fmt.Errorf("model.base_url must be configured")
	}
	// The explicit no-charge override is only meaningful for custom
	// OpenAI-compatible endpoints. Never carry that setting over to the
	// dedicated OpenAI provider, which can incur normal API charges.
	if cfg.NoCharge && cfg.Provider == "openai_compatible" {
		capture.NoCharge = true
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid model.base_url %q", cfg.BaseURL)
	}
	key, err := resolveAPIKey(cfg)
	if err != nil {
		return nil, err
	}
	if cfg.Provider == "openai" {
		httpClient := newOpenAIModelHTTPClient()
		httpClient.Transport = &providerCacheTransport{
			next: httpClient.Transport, model: cfg.Model, retention: cfg.Caching.Retention,
			enabled: PromptCachingEnabled(cfg), openRouter: isOpenRouterURL(base),
		}
		requestHTTPClient := option.WithHTTPClient(httpClient)
		// OpenAI's Responses API is the first-class path for current reasoning
		// models and agentic function calling. Keep compatible/local providers
		// on Chat Completions for maximum endpoint compatibility.
		client, err := openai.NewResponses(
			cfg.Model,
			openai.WithBaseURL(base),
			openai.WithAPIKey(key),
			openai.WithRequestOptions(requestHTTPClient),
		)
		if err != nil {
			return nil, fmt.Errorf("initialize OpenAI Responses model %q: %w", cfg.Model, err)
		}
		reliable := &reliableModel{
			inner: client, provider: UsageProvider(cfg), capture: capture,
			maxOutputTokens: cfg.MaxOutputTokens,
		}
		var streamModel agentic.StreamModel = client
		return &reliableStreamingModel{reliableModel: reliable, inner: streamModel}, nil
	}
	requestHTTPClient := option.WithHTTPClient(newModelHTTPClient())
	client, err := openai.New(
		cfg.Model,
		openai.WithBaseURL(base),
		openai.WithAPIKey(key),
		openai.WithRequestOptions(requestHTTPClient),
	)
	if err != nil {
		return nil, fmt.Errorf("initialize %s model %q: %w", cfg.Provider, cfg.Model, err)
	}
	reliable := &reliableModel{
		inner: client, provider: UsageProvider(cfg), capture: capture,
		maxOutputTokens: cfg.MaxOutputTokens,
	}
	var streamModel agentic.StreamModel = client
	return &reliableStreamingModel{reliableModel: reliable, inner: streamModel}, nil
}

// newOpenAIModelHTTPClient applies the OpenAI Responses SSE compatibility
// filter while retaining the unbounded generation-timeout policy.
func newOpenAIModelHTTPClient() *http.Client {
	client := newModelHTTPClient()
	client.Transport = &sseEmptyEventFilteringTransport{next: client.Transport}
	return client
}

// newModelHTTPClient deliberately has no total request timeout and no
// response-header timeout. Local models can legitimately spend many minutes
// reasoning before sending their first token (or even their response headers).
// Connection establishment remains bounded by the standard transport's dial
// and TLS handshake timeouts, while the request context still supports an
// explicit user cancellation or application shutdown.
func newModelHTTPClient() *http.Client {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		// Preserve a caller-supplied or instrumented default transport rather
		// than replacing it with an unrelated transport.
		return &http.Client{Transport: http.DefaultTransport}
	}
	transport = transport.Clone()
	transport.ResponseHeaderTimeout = 0
	return &http.Client{Transport: transport}
}
