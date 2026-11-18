package websearch

import "context"

// Provider is the provider-neutral contract used by Coder's web tools.
// Implementations must bound response sizes and honor context cancellation.
type Provider interface {
	Search(ctx context.Context, request SearchRequest) (SearchResponse, error)
	Fetch(ctx context.Context, request FetchRequest) (FetchResponse, error)
}

// SearchRequest contains the query and bounded search options.
type SearchRequest struct {
	Query       string
	SearchDepth string
	Topic       string
	TimeRange   string
	MaxResults  int
}

// SearchResult is one ranked public-web source returned by a provider.
type SearchResult struct {
	Title       string  `json:"title"`
	URL         string  `json:"url"`
	Content     string  `json:"content"`
	PublishedAt string  `json:"published_at,omitempty"`
	Score       float64 `json:"score,omitempty"`
}

// SearchResponse contains a provider answer and its cited source results.
type SearchResponse struct {
	Answer  string         `json:"answer,omitempty"`
	Results []SearchResult `json:"results"`
}

// FetchRequest identifies a public page to retrieve and an optional focus query.
type FetchRequest struct {
	URL   string
	Query string
}

// FetchResponse contains the retrieved page content and whether it was truncated.
type FetchResponse struct {
	URL       string `json:"url"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
}
