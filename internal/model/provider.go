package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/openai/openai-go/option"
	agentic "github.com/regularkevvv/agentic"
	"github.com/regularkevvv/agentic/provider/openai"
	"github.com/ubpat16/coder/internal/config"
)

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

func Connect(cfg config.ModelConfig) (agentic.Model, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("model.model must be selected")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, fmt.Errorf("model.base_url must be configured")
	}
	parsed, err := url.Parse(base)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid model.base_url %q", cfg.BaseURL)
	}
	key := strings.TrimSpace(cfg.APIKey)
	if key == "" {
		key = "coder-local"
	}
	client, err := openai.New(
		cfg.Model,
		openai.WithBaseURL(base),
		openai.WithAPIKey(key),
		openai.WithRequestOptions(option.WithHTTPClient(newModelHTTPClient())),
	)
	if err != nil {
		return nil, fmt.Errorf("initialize %s model %q: %w", cfg.Provider, cfg.Model, err)
	}
	reliable := &reliableModel{inner: client}
	// openai.New returns a concrete *openai.Model, not an interface value.
	// The pinned provider implements both Agentic model interfaces, so assign
	// it directly to the streaming interface instead of using a type assertion.
	var streamModel agentic.StreamModel = client
	return &reliableStreamingModel{reliableModel: reliable, inner: streamModel}, nil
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
