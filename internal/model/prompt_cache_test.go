package model

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/session"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestOpenRouterTransportAddsSessionAndAnthropicCacheControl(t *testing.T) {
	var captured map[string]any
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
		}),
		model: "anthropic/claude-sonnet-4.6", retention: "short", enabled: true, openRouter: true,
	}
	request := httptestRequest(t, session.WithID(context.Background(), "0123456789abcdef01234567"))
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if got := captured["session_id"]; got != "0123456789abcdef01234567" {
		t.Fatalf("session_id = %#v, want stable session ID", got)
	}
	cacheControl, ok := captured["cache_control"].(map[string]any)
	if !ok || cacheControl["type"] != "ephemeral" {
		t.Fatalf("cache_control = %#v, want ephemeral", captured["cache_control"])
	}
	if _, exists := cacheControl["ttl"]; exists {
		t.Fatalf("short retention unexpectedly set a TTL: %#v", cacheControl)
	}
}

func TestOpenRouterTransportAddsLongAnthropicRetention(t *testing.T) {
	var captured map[string]any
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}),
		model: "anthropic/claude-sonnet-4.6", retention: "long", enabled: true, openRouter: true,
	}
	request := httptestRequest(t, context.Background())
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	cacheControl := captured["cache_control"].(map[string]any)
	if cacheControl["ttl"] != "1h" {
		t.Fatalf("cache_control TTL = %#v, want 1h", cacheControl["ttl"])
	}
}

func TestResponsesTransportMovesGPT62InstructionsIntoDeveloperPrefix(t *testing.T) {
	var captured map[string]any
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			if err := json.NewDecoder(request.Body).Decode(&captured); err != nil {
				return nil, err
			}
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}),
		model: "gpt-6.2-sol", enabled: true,
	}
	request, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/responses", strings.NewReader(`{"model":"gpt-6.2-sol","instructions":"Stable system prompt","input":[{"type":"message","role":"user","content":"Hi"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if _, exists := captured["instructions"]; exists {
		t.Fatalf("top-level instructions were not moved: %#v", captured)
	}
	items, ok := captured["input"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("input = %#v, want leading developer plus existing user message", captured["input"])
	}
	developer, ok := items[0].(map[string]any)
	if !ok || developer["role"] != "developer" || developer["content"] != "Stable system prompt" {
		t.Fatalf("first input item = %#v, want stable developer message", items[0])
	}
}

func TestUsesCacheableDeveloperPrefixOnlyForGPT62AndLater(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "gpt-6-sol", want: false},
		{model: "gpt-6.1-sol", want: false},
		{model: "gpt-6.2-sol", want: true},
		{model: "openai/gpt-6.3-codex", want: true},
		{model: "gpt-7-sol", want: true},
		{model: "anthropic/claude-sonnet", want: false},
	}
	for _, test := range tests {
		t.Run(test.model, func(t *testing.T) {
			if got := usesCacheableDeveloperPrefix(test.model); got != test.want {
				t.Fatalf("usesCacheableDeveloperPrefix(%q) = %t, want %t", test.model, got, test.want)
			}
		})
	}
}

func TestOpenRouterTransportRestoresUnchangedBody(t *testing.T) {
	want := `{"model":"openai/gpt-test","input":"hello"}`
	var got string
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			body, err := io.ReadAll(request.Body)
			got = string(body)
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, err
		}),
		model: "openai/gpt-test", enabled: true, openRouter: true,
	}
	request, err := http.NewRequest(http.MethodPost, "https://openrouter.ai/api/v1/responses", strings.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if got != want {
		t.Fatalf("request body = %q, want original %q", got, want)
	}
}

func TestOpenRouterTransportDoesNotChangeRequestWhenCachingDisabled(t *testing.T) {
	var body string
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			data, err := io.ReadAll(request.Body)
			body = string(data)
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, err
		}),
		model: "anthropic/claude-sonnet-4.6", enabled: false, openRouter: true,
	}
	request := httptestRequest(t, session.WithID(context.Background(), "0123456789abcdef01234567"))
	if _, err := transport.RoundTrip(request); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if strings.Contains(body, "session_id") || strings.Contains(body, "cache_control") {
		t.Fatalf("disabled caching modified the request body: %s", body)
	}
}

func TestProviderCacheTransportObservesCacheWritesFromJSONUsage(t *testing.T) {
	observer := &cacheWriteObserver{}
	transport := &providerCacheTransport{
		next: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"usage":{"input_tokens_details":{"cache_write_tokens":321}}}`)),
			}, nil
		}),
	}
	request := httptestRequest(t, context.WithValue(context.Background(), cacheWriteContextKey{}, observer))
	response, err := transport.RoundTrip(request)
	if err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	defer response.Body.Close()
	if got := observer.count(); got != 321 {
		t.Fatalf("observed cache write tokens = %d, want 321", got)
	}
	if body, err := io.ReadAll(response.Body); err != nil || !strings.Contains(string(body), `"cache_write_tokens":321`) {
		t.Fatalf("restored response body = %q, error = %v", body, err)
	}
}

func TestCacheWriteObserverReadsResponsesSSEUsage(t *testing.T) {
	observer := &cacheWriteObserver{}
	body := "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens_details\":{\"cache_write_tokens\":123}}}}\n\n"
	stream := &cacheUsageReadCloser{body: io.NopCloser(strings.NewReader(body)), observer: observer}
	if _, err := io.ReadAll(stream); err != nil {
		t.Fatalf("read SSE body: %v", err)
	}
	if got := observer.count(); got != 123 {
		t.Fatalf("cache write tokens = %d, want 123", got)
	}
}

func TestCacheWriteObserverDoesNotDoubleCountTerminalUsage(t *testing.T) {
	observer := &cacheWriteObserver{}
	observer.observe(120)
	observer.observe(120)
	observer.observe(96)
	if got := observer.count(); got != 120 {
		t.Fatalf("cache write tokens = %d, want max observed value 120", got)
	}
}

func TestCacheWriteTokensFromAnthropicUsage(t *testing.T) {
	payload := `{"usage":{"cache_creation":{"ephemeral_5m_input_tokens":80,"ephemeral_1h_input_tokens":20}}}`
	if got := cacheWriteTokensFromJSON([]byte(payload)); got != 100 {
		t.Fatalf("cache write tokens = %d, want 100", got)
	}
}

func httptestRequest(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://openrouter.ai/api/v1/responses", strings.NewReader(`{"model":"anthropic/claude-sonnet-4.6","input":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	return request
}
