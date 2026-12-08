package engine

import "time"

// UsageReportFilter is shared by report and CSV export. Until is exclusive.
// When both bounds are omitted the engine uses the most recent 30 days.
type UsageReportFilter struct {
	From      time.Time `json:"from,omitempty"`
	Until     time.Time `json:"until,omitempty"`
	Provider  string    `json:"provider,omitempty"`
	Model     string    `json:"model,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	TaskID    string    `json:"task_id,omitempty"`
}

// UsageAggregate is a bounded aggregate for one report dimension.
type UsageAggregate struct {
	Key                      string  `json:"key"`
	Provider                 string  `json:"provider,omitempty"`
	Model                    string  `json:"model,omitempty"`
	Requests                 int     `json:"requests"`
	KnownCostRequests        int     `json:"known_cost_requests"`
	InputTokens              int64   `json:"input_tokens"`
	OutputTokens             int64   `json:"output_tokens"`
	CachedInputTokens        int64   `json:"cached_input_tokens"`
	CacheWriteInputTokens    int64   `json:"cache_write_input_tokens"`
	CacheReadRequests        int     `json:"cache_read_requests"`
	CacheWriteRequests       int     `json:"cache_write_requests"`
	NoCacheInputCostUSD      float64 `json:"no_cache_input_cost_usd"`
	ActualInputCostUSD       float64 `json:"actual_input_cost_usd"`
	CacheSavingsUSD          float64 `json:"cache_savings_usd"`
	ReasoningTokens          int64   `json:"reasoning_tokens"`
	TotalTokens              int64   `json:"total_tokens"`
	EstimatedSpendUSD        float64 `json:"estimated_spend_usd"`
	UnknownPricingRequests   int     `json:"unknown_pricing_requests"`
	UnavailableUsageRequests int     `json:"unavailable_usage_requests"`
	NoChargeRequests         int     `json:"no_charge_requests"`
}

// UsageReport is a point-in-time report based on the persisted request-level
// usage and price snapshots. Unknown pricing is separate from zero spend.
type UsageReport struct {
	Filter                    UsageReportFilter `json:"filter"`
	Requests                  int               `json:"requests"`
	SucceededRequests         int               `json:"succeeded_requests"`
	FailedRequests            int               `json:"failed_requests"`
	InputTokens               int64             `json:"input_tokens"`
	OutputTokens              int64             `json:"output_tokens"`
	CachedInputTokens         int64             `json:"cached_input_tokens"`
	CacheWriteInputTokens     int64             `json:"cache_write_input_tokens"`
	CacheReadRequests         int               `json:"cache_read_requests"`
	CacheWriteRequests        int               `json:"cache_write_requests"`
	CacheHitRate              float64           `json:"cache_hit_rate"`
	NoCacheInputCostUSD       float64           `json:"no_cache_input_cost_usd"`
	ActualInputCostUSD        float64           `json:"actual_input_cost_usd"`
	CacheSavingsUSD           float64           `json:"cache_savings_usd"`
	CacheSavingsKnownRequests int               `json:"cache_savings_known_requests"`
	ReasoningTokens           int64             `json:"reasoning_tokens"`
	TotalTokens               int64             `json:"total_tokens"`
	EstimatedSpendUSD         float64           `json:"estimated_spend_usd"`
	UnknownPricingRequests    int               `json:"unknown_pricing_requests"`
	UnavailableUsageRequests  int               `json:"unavailable_usage_requests"`
	NoChargeRequests          int               `json:"no_charge_requests"`
	TrackedTasks              int               `json:"tracked_tasks"`
	AverageCostTasks          int               `json:"average_cost_tasks"`
	AverageTaskCostUSD        float64           `json:"average_task_cost_usd"`
	ByProvider                []UsageAggregate  `json:"by_provider"`
	ByModel                   []UsageAggregate  `json:"by_model"`
	BySession                 []UsageAggregate  `json:"by_session"`
	ByTask                    []UsageAggregate  `json:"by_task"`
	ByDay                     []UsageAggregate  `json:"by_day"`
	ByProviderTruncated       bool              `json:"by_provider_truncated"`
	ByModelTruncated          bool              `json:"by_model_truncated"`
	BySessionTruncated        bool              `json:"by_session_truncated"`
	ByTaskTruncated           bool              `json:"by_task_truncated"`
	ByDayTruncated            bool              `json:"by_day_truncated"`
}

// UsageCSVExport contains CSV bytes and a suggested filename, never a
// filesystem path. The desktop host must request a native save destination.
type UsageCSVExport struct {
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Content     string    `json:"content"`
	RecordCount int       `json:"record_count"`
	SizeBytes   int       `json:"size_bytes"`
	GeneratedAt time.Time `json:"generated_at"`
}
