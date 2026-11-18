package websearch

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const tavilyBaseURL = "https://api.tavily.com"

const (
	maxQueryLength       = 400
	maxAPIResponseBytes  = 2 << 20
	maxErrorBodyBytes    = 1024
	maxSearchSnippetSize = 2000
)

// Tavily implements Provider using Tavily's Search and Extract REST endpoints.
// The API key is only held in memory and is sent using a Bearer authorization header.
type Tavily struct {
	apiKey          string
	baseURL         string
	httpClient      *http.Client
	maxContentBytes int
}

func NewTavily(apiKey string, timeout time.Duration, maxContentBytes int) (*Tavily, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, fmt.Errorf("Tavily API key is empty")
	}
	if timeout <= 0 {
		return nil, fmt.Errorf("web request timeout must be positive")
	}
	if maxContentBytes < 1024 {
		return nil, fmt.Errorf("web max content bytes must be at least 1024")
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return newTavily(apiKey, tavilyBaseURL, client, maxContentBytes), nil
}

func newTavily(apiKey, baseURL string, client *http.Client, maxContentBytes int) *Tavily {
	return &Tavily{
		apiKey: strings.TrimSpace(apiKey), baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: client, maxContentBytes: maxContentBytes,
	}
}

func (t *Tavily) Search(ctx context.Context, in SearchRequest) (SearchResponse, error) {
	query := strings.TrimSpace(in.Query)
	if query == "" {
		return SearchResponse{}, fmt.Errorf("search query is required")
	}
	if len(query) > maxQueryLength {
		return SearchResponse{}, fmt.Errorf("search query must be %d characters or fewer", maxQueryLength)
	}
	if in.MaxResults < 1 || in.MaxResults > 10 {
		return SearchResponse{}, fmt.Errorf("max_results must be between 1 and 10")
	}
	if in.Topic == "" {
		in.Topic = "general"
	}
	if in.Topic != "general" && in.Topic != "news" && in.Topic != "finance" {
		return SearchResponse{}, fmt.Errorf("topic must be general, news, or finance")
	}
	if in.TimeRange != "" && in.TimeRange != "day" && in.TimeRange != "week" && in.TimeRange != "month" && in.TimeRange != "year" {
		return SearchResponse{}, fmt.Errorf("time_range must be day, week, month, or year")
	}

	depth := in.SearchDepth
	if depth == "" {
		depth = "basic"
	}
	if depth != "basic" && depth != "advanced" && depth != "fast" && depth != "ultra-fast" {
		return SearchResponse{}, fmt.Errorf("search_depth must be basic, advanced, fast, or ultra-fast")
	}
	payload := map[string]any{
		"query": query, "search_depth": depth, "topic": in.Topic,
		"max_results": in.MaxResults, "include_answer": true,
		"include_raw_content": false, "include_images": false,
	}
	if in.TimeRange != "" {
		payload["time_range"] = in.TimeRange
	}
	var response struct {
		Answer  string `json:"answer"`
		Results []struct {
			Title       string  `json:"title"`
			URL         string  `json:"url"`
			Content     string  `json:"content"`
			PublishedAt string  `json:"published_date"`
			Score       float64 `json:"score"`
		} `json:"results"`
	}
	if err := t.postJSON(ctx, "/search", payload, &response); err != nil {
		return SearchResponse{}, err
	}
	out := SearchResponse{Answer: truncateUTF8(response.Answer, maxSearchSnippetSize)}
	out.Results = make([]SearchResult, 0, len(response.Results))
	for _, result := range response.Results {
		safeURL, err := validatePublicHTTPSURL(result.URL)
		if err != nil {
			// Do not expose unsafe or malformed destinations to the model.
			continue
		}
		out.Results = append(out.Results, SearchResult{
			Title: truncateUTF8(strings.TrimSpace(result.Title), 300), URL: safeURL,
			Content:     truncateUTF8(strings.TrimSpace(result.Content), maxSearchSnippetSize),
			PublishedAt: strings.TrimSpace(result.PublishedAt), Score: result.Score,
		})
	}
	return out, nil
}

func (t *Tavily) Fetch(ctx context.Context, in FetchRequest) (FetchResponse, error) {
	target, err := validatePublicHTTPSURL(in.URL)
	if err != nil {
		return FetchResponse{}, err
	}
	payload := map[string]any{
		"urls": []string{target}, "extract_depth": "basic", "format": "markdown",
	}
	if query := strings.TrimSpace(in.Query); query != "" {
		if len(query) > maxQueryLength {
			return FetchResponse{}, fmt.Errorf("fetch query must be %d characters or fewer", maxQueryLength)
		}
		payload["query"] = query
	}
	var response struct {
		Results []struct {
			URL        string `json:"url"`
			RawContent string `json:"raw_content"`
		} `json:"results"`
		FailedResults []struct {
			URL   string `json:"url"`
			Error string `json:"error"`
		} `json:"failed_results"`
	}
	if err := t.postJSON(ctx, "/extract", payload, &response); err != nil {
		return FetchResponse{}, err
	}
	for _, result := range response.Results {
		if strings.EqualFold(strings.TrimSpace(result.URL), target) || len(response.Results) == 1 {
			content := strings.TrimSpace(result.RawContent)
			truncated := len(content) > t.maxContentBytes
			if truncated {
				content = truncateUTF8(content, t.maxContentBytes)
			}
			return FetchResponse{URL: target, Content: content, Truncated: truncated}, nil
		}
	}
	if len(response.FailedResults) > 0 {
		message := strings.TrimSpace(response.FailedResults[0].Error)
		if message == "" {
			message = "the provider could not extract this page"
		}
		return FetchResponse{}, fmt.Errorf("web page extraction failed: %s", truncateUTF8(message, 300))
	}
	return FetchResponse{}, fmt.Errorf("web page extraction returned no content")
}

func (t *Tavily) postJSON(ctx context.Context, path string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode web request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create web request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	resp, err := t.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("web provider request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		if len(message) == 0 {
			return fmt.Errorf("web provider returned HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("web provider returned HTTP %d: %s", resp.StatusCode, truncateUTF8(strings.TrimSpace(string(message)), maxErrorBodyBytes))
	}
	limited := io.LimitReader(resp.Body, maxAPIResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("read web provider response: %w", err)
	}
	if len(data) > maxAPIResponseBytes {
		return fmt.Errorf("web provider response exceeded %d bytes", maxAPIResponseBytes)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode web provider response: %w", err)
	}
	return nil
}

// validatePublicHTTPSURL rejects schemes and destinations that should never be
// sent to an external extraction service. Tavily performs the actual page fetch;
// this validation is a guard against obvious local/private targets, not a claim
// that it controls DNS resolution at the remote provider.
func validatePublicHTTPSURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("web_fetch only accepts HTTPS URLs")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("web_fetch does not accept URLs containing credentials")
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" {
		return "", fmt.Errorf("web_fetch URL must include a hostname")
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return "", fmt.Errorf("web_fetch only accepts the default HTTPS port")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".test") || strings.HasSuffix(host, ".invalid") {
		return "", fmt.Errorf("web_fetch does not accept local or reserved hostnames")
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
			return "", fmt.Errorf("web_fetch does not accept private or non-public IP addresses")
		}
	} else if !strings.Contains(host, ".") {
		return "", fmt.Errorf("web_fetch requires a fully qualified public hostname")
	}
	parsed.Fragment = ""
	return parsed.String(), nil
}

func truncateUTF8(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	value = value[:limit]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + "\n[content truncated]"
}
