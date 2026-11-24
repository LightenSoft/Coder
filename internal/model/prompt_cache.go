package model

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/session"
)

// PromptCachingEnabled resolves the user policy against the endpoint type.
// Local providers are never sent cloud-cache parameters, even when mode is
// explicitly enabled.
func PromptCachingEnabled(cfg config.ModelConfig) bool {
	if cfg.Caching.Mode == "disabled" || cfg.Provider != "openai" {
		return false
	}
	// Explicit opt-in permits a custom Responses-compatible endpoint. Auto
	// mode is deliberately limited to endpoints with known cache semantics.
	if cfg.Caching.Mode == "enabled" {
		return true
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		// Connect defaults an omitted OpenAI base URL to api.openai.com.
		return true
	}
	return isOpenAIURL(cfg.BaseURL) || isOpenRouterURL(cfg.BaseURL)
}

// UsageProvider separates OpenRouter pricing from direct OpenAI pricing even
// though both use the OpenAI-compatible Responses transport.
func UsageProvider(cfg config.ModelConfig) string {
	if isOpenRouterURL(cfg.BaseURL) {
		return "openrouter"
	}
	return cfg.Provider
}

func isOpenRouterURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host == "openrouter.ai" || strings.HasSuffix(host, ".openrouter.ai")
}

func isOpenAIURL(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), "api.openai.com")
}

// providerCacheTransport adds provider-specific request cache controls and
// observes cache-write usage while preserving streaming response bodies.
// Agentic already emits prompt_cache_key through PromptCacheConfig.
type providerCacheTransport struct {
	next       http.RoundTripper
	model      string
	retention  string
	enabled    bool
	openRouter bool
}

func (t *providerCacheTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	next := t.next
	if next == nil {
		next = http.DefaultTransport
	}

	request := req
	rewriteInstructions := t.enabled && usesCacheableDeveloperPrefix(t.model)
	inspectOpenRouter := t.openRouter && t.enabled
	if req != nil && req.URL != nil && req.Method == http.MethodPost && req.Body != nil &&
		strings.HasSuffix(strings.TrimRight(req.URL.Path, "/"), "/responses") && (inspectOpenRouter || rewriteInstructions) {
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(body, &payload); err != nil {
			return nil, err
		}
		if payload == nil {
			payload = make(map[string]json.RawMessage)
		}
		changed := false
		if inspectOpenRouter {
			if sessionID, ok := session.IDFromContext(req.Context()); ok && len(sessionID) <= 256 {
				if _, exists := payload["session_id"]; !exists {
					encoded, _ := json.Marshal(sessionID)
					payload["session_id"] = encoded
					changed = true
				}
			}
			if isAnthropicRoute(t.model) {
				if _, exists := payload["cache_control"]; !exists {
					cacheControl := map[string]string{"type": "ephemeral"}
					if t.retention == "long" {
						cacheControl["ttl"] = "1h"
					}
					encoded, _ := json.Marshal(cacheControl)
					payload["cache_control"] = encoded
					changed = true
				}
			}
		}
		if rewriteInstructions && moveInstructionsToDeveloperInput(payload) {
			changed = true
		}
		encodedBody := body
		if changed {
			encodedBody, err = json.Marshal(payload)
			if err != nil {
				return nil, err
			}
		}
		// The body has been consumed for inspection. Always restore it, even
		// when no provider-specific fields needed to be added.
		request = req.Clone(req.Context())
		request.Body = io.NopCloser(bytes.NewReader(encodedBody))
		request.ContentLength = int64(len(encodedBody))
		request.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(encodedBody)), nil
		}
		request.Header = req.Header.Clone()
		request.Header.Set("Content-Length", strconv.FormatInt(request.ContentLength, 10))
	}

	resp, err := next.RoundTrip(request)
	if err != nil || resp == nil || resp.Body == nil || req == nil {
		return resp, err
	}
	observer := cacheWriteObserverFromContext(req.Context())
	if observer == nil {
		return resp, nil
	}
	if isEventStreamContentType(resp.Header.Get("Content-Type")) {
		resp.Body = &cacheUsageReadCloser{body: resp.Body, observer: observer}
		return resp, nil
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		observer.observe(cacheWriteTokensFromJSON(body))
		resp.Body = io.NopCloser(bytes.NewReader(body))
		resp.ContentLength = int64(len(body))
		resp.Header.Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	return resp, nil
}

// usesCacheableDeveloperPrefix identifies OpenAI GPT-6.2+ models. For these
// models, Responses API top-level instructions are outside the reusable input
// prefix, so Coder moves its stable system prompt into the first developer
// input message before the request is sent.
func usesCacheableDeveloperPrefix(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if slash := strings.LastIndex(model, "/"); slash >= 0 {
		model = model[slash+1:]
	}
	index := strings.Index(model, "gpt-")
	if index < 0 {
		return false
	}
	version := model[index+len("gpt-"):]
	majorText, minorText, hasMinor := strings.Cut(version, ".")
	majorEnd := 0
	for majorEnd < len(majorText) && majorText[majorEnd] >= '0' && majorText[majorEnd] <= '9' {
		majorEnd++
	}
	if majorEnd == 0 {
		return false
	}
	major, err := strconv.Atoi(majorText[:majorEnd])
	if err != nil || major > 6 {
		return err == nil && major > 6
	}
	if major < 6 || !hasMinor {
		return false
	}
	minorEnd := 0
	for minorEnd < len(minorText) && minorText[minorEnd] >= '0' && minorText[minorEnd] <= '9' {
		minorEnd++
	}
	if minorEnd == 0 {
		return false
	}
	minor, err := strconv.Atoi(minorText[:minorEnd])
	return err == nil && minor >= 2
}

// moveInstructionsToDeveloperInput relocates the Responses API instructions
// string into a leading developer message. It leaves requests untouched when
// the input shape is not one the transport can safely preserve.
func moveInstructionsToDeveloperInput(payload map[string]json.RawMessage) bool {
	instructionsRaw, exists := payload["instructions"]
	if !exists {
		return false
	}
	var instructions string
	if json.Unmarshal(instructionsRaw, &instructions) != nil || strings.TrimSpace(instructions) == "" {
		return false
	}

	var items []json.RawMessage
	if inputRaw, exists := payload["input"]; exists {
		trimmed := bytes.TrimSpace(inputRaw)
		if len(trimmed) == 0 {
			return false
		}
		if trimmed[0] == '[' {
			if json.Unmarshal(trimmed, &items) != nil {
				return false
			}
		} else if trimmed[0] == '"' {
			var inputText string
			if json.Unmarshal(trimmed, &inputText) != nil {
				return false
			}
			userMessage, err := json.Marshal(map[string]string{
				"type": "message", "role": "user", "content": inputText,
			})
			if err != nil {
				return false
			}
			items = append(items, userMessage)
		} else {
			return false
		}
	}

	developerMessage, err := json.Marshal(map[string]string{
		"type": "message", "role": "developer", "content": instructions,
	})
	if err != nil {
		return false
	}
	items = append([]json.RawMessage{developerMessage}, items...)
	encodedInput, err := json.Marshal(items)
	if err != nil {
		return false
	}
	payload["input"] = encodedInput
	delete(payload, "instructions")
	return true
}

func isAnthropicRoute(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(model, "anthropic/") || strings.HasPrefix(model, "anthropic:")
}

type cacheWriteContextKey struct{}

// cacheWriteObserver captures cache-write fields that the pinned Agentic
// OpenAI Responses adapter currently does not expose in its normalized Usage.
type cacheWriteObserver struct {
	mu     sync.Mutex
	tokens int64
}

func withCacheWriteObserver(ctx context.Context) (context.Context, *cacheWriteObserver) {
	observer := &cacheWriteObserver{}
	return context.WithValue(ctx, cacheWriteContextKey{}, observer), observer
}

func cacheWriteObserverFromContext(ctx context.Context) *cacheWriteObserver {
	observer, _ := ctx.Value(cacheWriteContextKey{}).(*cacheWriteObserver)
	return observer
}

func (o *cacheWriteObserver) observe(tokens int64) {
	if o == nil || tokens <= 0 {
		return
	}
	o.mu.Lock()
	// Responses streams can repeat aggregate usage in terminal events. Keep
	// the largest observed per-request value rather than summing duplicates.
	if tokens > o.tokens {
		o.tokens = tokens
	}
	o.mu.Unlock()
}

func (o *cacheWriteObserver) count() int64 {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.tokens
}

// cacheUsageReadCloser observes usage metadata in a Responses SSE stream
// without buffering or delaying streamed text events.
type cacheUsageReadCloser struct {
	body     io.ReadCloser
	observer *cacheWriteObserver
	pending  []byte
}

func (r *cacheUsageReadCloser) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		r.pending = append(r.pending, p[:n]...)
		r.consumeLines(false)
	}
	if err == io.EOF {
		r.consumeLines(true)
	}
	return n, err
}

func (r *cacheUsageReadCloser) consumeLines(flush bool) {
	for {
		index := bytes.IndexByte(r.pending, '\n')
		if index < 0 {
			break
		}
		line := strings.TrimSpace(string(r.pending[:index]))
		r.pending = r.pending[index+1:]
		r.observeLine(line)
	}
	if flush && len(r.pending) > 0 {
		r.observeLine(strings.TrimSpace(string(r.pending)))
		r.pending = nil
	}
	// A single SSE data line should not be unbounded. Dropping an oversized
	// metadata line is safer than allowing an upstream response to grow memory.
	if len(r.pending) > 8*1024*1024 {
		r.pending = nil
	}
}

func (r *cacheUsageReadCloser) observeLine(line string) {
	if !strings.HasPrefix(line, "data:") {
		return
	}
	payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if payload == "" || payload == "[DONE]" {
		return
	}
	r.observer.observe(cacheWriteTokensFromJSON([]byte(payload)))
}

func (r *cacheUsageReadCloser) Close() error { return r.body.Close() }

func cacheWriteTokensFromJSON(data []byte) int64 {
	var root map[string]json.RawMessage
	if json.Unmarshal(data, &root) != nil {
		return 0
	}
	if response, ok := root["response"]; ok {
		var decoded map[string]json.RawMessage
		if json.Unmarshal(response, &decoded) != nil {
			return 0
		}
		root = decoded
	}
	usageRaw, ok := root["usage"]
	if !ok {
		return 0
	}
	var details map[string]json.RawMessage
	var usagePayload map[string]json.RawMessage
	if json.Unmarshal(usageRaw, &usagePayload) != nil {
		return 0
	}
	if raw, exists := usagePayload["input_tokens_details"]; exists {
		_ = json.Unmarshal(raw, &details)
	}
	if tokens := jsonInt64(details, "cache_write_tokens", "cache_creation_input_tokens"); tokens > 0 {
		return tokens
	}
	if tokens := jsonInt64(usagePayload, "cache_creation_input_tokens"); tokens > 0 {
		return tokens
	}
	if raw, exists := usagePayload["cache_creation"]; exists {
		var creation map[string]json.RawMessage
		if json.Unmarshal(raw, &creation) == nil {
			return jsonInt64(creation, "ephemeral_5m_input_tokens") + jsonInt64(creation, "ephemeral_1h_input_tokens")
		}
	}
	return 0
}

func jsonInt64(values map[string]json.RawMessage, keys ...string) int64 {
	for _, key := range keys {
		raw, ok := values[key]
		if !ok {
			continue
		}
		var value int64
		if json.Unmarshal(raw, &value) == nil && value > 0 {
			return value
		}
	}
	return 0
}
