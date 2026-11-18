package websearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testTavily(server *httptest.Server, maxContentBytes int) *Tavily {
	client := &http.Client{Timeout: time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	return newTavily("test-token", server.URL, client, maxContentBytes)
}

func TestTavilySearchSendsExpectedRequestAndFiltersUnsafeURLs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/search" {
			t.Errorf("request = %s %s, want POST /search", r.Method, r.URL.Path)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if payload["query"] != "Go release notes" || payload["search_depth"] != "advanced" || payload["topic"] != "news" || payload["max_results"] != float64(3) || payload["time_range"] != "week" {
			t.Errorf("request payload = %#v", payload)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"answer":"Summary","results":[{"title":"Official Go","url":"https://go.dev/doc/","content":"Release details","published_date":"2026-11-01","score":0.98},{"title":"Local target","url":"https://127.0.0.1/admin","content":"not safe"},{"title":"HTTP target","url":"http://example.com","content":"not safe"}]}`)
	}))
	defer server.Close()

	client := testTavily(server, 4096)
	got, err := client.Search(context.Background(), SearchRequest{
		Query: "Go release notes", SearchDepth: "advanced", Topic: "news", TimeRange: "week", MaxResults: 3,
	})
	if err != nil {
		t.Fatalf("Search() error = %v", err)
	}
	if got.Answer != "Summary" || len(got.Results) != 1 {
		t.Fatalf("Search() = %+v, want answer and only one safe result", got)
	}
	if got.Results[0].URL != "https://go.dev/doc/" || got.Results[0].PublishedAt != "2026-11-01" {
		t.Fatalf("safe result = %+v", got.Results[0])
	}
}

func TestTavilyFetchUsesExtractAndTruncatesContent(t *testing.T) {
	content := strings.Repeat("x", 1400)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/extract" {
			t.Errorf("request = %s %s, want POST /extract", r.Method, r.URL.Path)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
			return
		}
		var payload struct {
			URLs         []string `json:"urls"`
			Format       string   `json:"format"`
			ExtractDepth string   `json:"extract_depth"`
			Query        string   `json:"query"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if len(payload.URLs) != 1 || payload.URLs[0] != "https://go.dev/doc/" || payload.Format != "markdown" || payload.ExtractDepth != "basic" || payload.Query != "release notes" {
			t.Errorf("request payload = %+v", payload)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"results":[{"url":"https://go.dev/doc/","raw_content":%q}]}`, content)
	}))
	defer server.Close()

	got, err := testTavily(server, 1024).Fetch(context.Background(), FetchRequest{URL: "https://go.dev/doc/", Query: "release notes"})
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if !got.Truncated || !strings.HasPrefix(got.Content, strings.Repeat("x", 1024)) || !strings.Contains(got.Content, "[content truncated]") {
		t.Fatalf("Fetch() did not truncate content as expected: truncated=%v len=%d", got.Truncated, len(got.Content))
	}
}

func TestValidatePublicHTTPSURLRejectsUnsafeTargets(t *testing.T) {
	for _, raw := range []string{
		"http://example.com/",
		"file:///etc/passwd",
		"https://localhost/",
		"https://service.internal/",
		"https://127.0.0.1/",
		"https://169.254.169.254/latest/meta-data/",
		"https://[::1]/",
		"https://user:pass@example.com/",
		"https://example.com:8443/",
		"https://single-label/",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := validatePublicHTTPSURL(raw); err == nil {
				t.Fatalf("validatePublicHTTPSURL(%q) succeeded, want error", raw)
			}
		})
	}
}

func TestValidatePublicHTTPSURLAcceptsPublicHTTPSURL(t *testing.T) {
	got, err := validatePublicHTTPSURL("https://Example.com/path?q=1#section")
	if err != nil {
		t.Fatalf("validatePublicHTTPSURL() error = %v", err)
	}
	if got != "https://Example.com/path?q=1" {
		t.Fatalf("normalized URL = %q", got)
	}
}

func TestTavilySearchRejectsInvalidInputWithoutRequest(t *testing.T) {
	client := newTavily("key", "https://api.tavily.com", &http.Client{Timeout: time.Second}, 4096)
	for _, request := range []SearchRequest{
		{Query: " ", MaxResults: 2},
		{Query: strings.Repeat("a", maxQueryLength+1), MaxResults: 2},
		{Query: "valid", MaxResults: 11},
		{Query: "valid", MaxResults: 2, Topic: "invalid"},
	} {
		if _, err := client.Search(context.Background(), request); err == nil {
			t.Fatalf("Search(%+v) succeeded, want validation error", request)
		}
	}
}
