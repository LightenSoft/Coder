package cost

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ubpat16/coder/internal/usage"
)

// Aggregate contains request and token totals for one reporting dimension.
type Aggregate struct {
	Key                      string
	Provider                 string
	Model                    string
	Requests                 int
	KnownCostRequests        int
	InputTokens              int64
	OutputTokens             int64
	CachedInputTokens        int64
	CacheWriteInputTokens    int64
	CacheReadRequests        int
	CacheWriteRequests       int
	NoCacheInputCostUSD      float64
	ActualInputCostUSD       float64
	CacheSavingsUSD          float64
	ReasoningTokens          int64
	TotalTokens              int64
	EstimatedSpendUSD        float64
	UnknownPricingRequests   int
	UnavailableUsageRequests int
	NoChargeRequests         int
}

// Report is an immutable snapshot of usage for a filter.
type Report struct {
	Filter                    usage.Filter
	Requests                  int
	SucceededRequests         int
	FailedRequests            int
	InputTokens               int64
	OutputTokens              int64
	CachedInputTokens         int64
	CacheWriteInputTokens     int64
	CacheReadRequests         int
	CacheWriteRequests        int
	CacheHitRate              float64
	NoCacheInputCostUSD       float64
	ActualInputCostUSD        float64
	CacheSavingsUSD           float64
	CacheSavingsKnownRequests int
	ReasoningTokens           int64
	TotalTokens               int64
	EstimatedSpendUSD         float64
	UnknownPricingRequests    int
	UnavailableUsageRequests  int
	NoChargeRequests          int
	TrackedTasks              int
	AverageCostTasks          int
	AverageTaskCostUSD        float64
	ByProvider                []Aggregate
	ByModel                   []Aggregate
	BySession                 []Aggregate
	ByTask                    []Aggregate
	ByDay                     []Aggregate
}

// ErrExportRecordLimitExceeded indicates that the filtered result contains
// more rows than the caller allowed to export.
var ErrExportRecordLimitExceeded = errors.New("usage export record limit exceeded")

// Service builds reports and exports request-level records.
type FlushFunc func(context.Context) error

type Service struct {
	repository usage.Repository
	flush      FlushFunc
}

func NewService(repository usage.Repository, flush ...FlushFunc) *Service {
	service := &Service{repository: repository}
	if len(flush) > 0 {
		service.flush = flush[0]
	}
	return service
}

func (s *Service) flushPending(ctx context.Context) error {
	if s.flush == nil {
		return nil
	}
	if err := s.flush(ctx); err != nil {
		return fmt.Errorf("flush pending usage records: %w", err)
	}
	return nil
}

func (s *Service) Report(ctx context.Context, filter usage.Filter) (Report, error) {
	if s == nil || s.repository == nil {
		return Report{}, fmt.Errorf("usage storage is unavailable")
	}
	if err := s.flushPending(ctx); err != nil {
		return Report{}, err
	}
	records, err := s.repository.Query(ctx, filter)
	if err != nil {
		return Report{}, err
	}
	report := Report{Filter: filter}
	providers := make(map[string]*Aggregate)
	models := make(map[string]*Aggregate)
	sessions := make(map[string]*Aggregate)
	tasks := make(map[string]*Aggregate)
	days := make(map[string]*Aggregate)
	for _, record := range records {
		report.Requests++
		if record.Succeeded {
			report.SucceededRequests++
		} else {
			report.FailedRequests++
		}
		report.InputTokens += record.InputTokens
		report.OutputTokens += record.OutputTokens
		report.CachedInputTokens += record.CachedInputTokens
		report.CacheWriteInputTokens += record.CacheWriteInputTokens
		if record.CachedInputTokens > 0 {
			report.CacheReadRequests++
		}
		if record.CacheWriteInputTokens > 0 {
			report.CacheWriteRequests++
		}
		if baseline, actual, ok := cacheInputEconomics(record); ok {
			report.NoCacheInputCostUSD += baseline
			report.ActualInputCostUSD += actual
			report.CacheSavingsUSD += baseline - actual
			report.CacheSavingsKnownRequests++
		}
		report.ReasoningTokens += record.ReasoningTokens
		report.TotalTokens += record.TotalTokens
		if record.EstimatedCostUSD != nil {
			report.EstimatedSpendUSD += *record.EstimatedCostUSD
		}
		switch record.PricingStatus {
		case usage.PricingUnknown:
			report.UnknownPricingRequests++
		case usage.PricingUsageUnavailable:
			report.UnavailableUsageRequests++
		case usage.PricingNoCharge:
			report.NoChargeRequests++
		}
		addRecord(providers, record.Provider, record)
		addRecord(models, record.Provider+"/"+record.Model, record)
		addRecord(sessions, record.SessionID, record)
		addRecord(tasks, record.TaskID, record)
		day := record.CreatedAt.Local().Format("2006-01-02")
		addRecord(days, day, record)
	}
	if report.InputTokens > 0 {
		report.CacheHitRate = float64(report.CachedInputTokens) / float64(report.InputTokens) * 100
	}
	report.ByProvider = sortedAggregates(providers)
	report.ByModel = sortedAggregates(models)
	report.BySession = sortedAggregates(sessions)
	report.ByTask = sortedAggregates(tasks)
	for _, task := range report.ByTask {
		if task.Key == "(unassigned)" {
			continue
		}
		report.TrackedTasks++
		// A task contributes to the average only when every recorded attempt
		// has a known cost. Partial totals would understate tasks that include
		// requests whose provider pricing or usage is unavailable.
		if task.Requests > 0 && task.KnownCostRequests == task.Requests {
			report.AverageCostTasks++
			report.AverageTaskCostUSD += task.EstimatedSpendUSD
		}
	}
	if report.AverageCostTasks > 0 {
		report.AverageTaskCostUSD /= float64(report.AverageCostTasks)
	}
	report.ByDay = sortedAggregates(days)
	sort.Slice(report.ByDay, func(i, j int) bool { return report.ByDay[i].Key < report.ByDay[j].Key })
	return report, nil
}

func addRecord(groups map[string]*Aggregate, key string, record usage.Record) {
	if key == "" {
		key = "(unassigned)"
	}
	aggregate := groups[key]
	if aggregate == nil {
		aggregate = &Aggregate{Key: key, Provider: record.Provider, Model: record.Model}
		groups[key] = aggregate
	}
	aggregate.Requests++
	aggregate.InputTokens += record.InputTokens
	aggregate.OutputTokens += record.OutputTokens
	aggregate.CachedInputTokens += record.CachedInputTokens
	aggregate.CacheWriteInputTokens += record.CacheWriteInputTokens
	if record.CachedInputTokens > 0 {
		aggregate.CacheReadRequests++
	}
	if record.CacheWriteInputTokens > 0 {
		aggregate.CacheWriteRequests++
	}
	if baseline, actual, ok := cacheInputEconomics(record); ok {
		aggregate.NoCacheInputCostUSD += baseline
		aggregate.ActualInputCostUSD += actual
		aggregate.CacheSavingsUSD += baseline - actual
	}
	aggregate.ReasoningTokens += record.ReasoningTokens
	aggregate.TotalTokens += record.TotalTokens
	if record.EstimatedCostUSD != nil {
		aggregate.EstimatedSpendUSD += *record.EstimatedCostUSD
		aggregate.KnownCostRequests++
	}
	switch record.PricingStatus {
	case usage.PricingUnknown:
		aggregate.UnknownPricingRequests++
	case usage.PricingUsageUnavailable:
		aggregate.UnavailableUsageRequests++
	case usage.PricingNoCharge:
		aggregate.NoChargeRequests++
	}
}

func sortedAggregates(groups map[string]*Aggregate) []Aggregate {
	result := make([]Aggregate, 0, len(groups))
	for _, aggregate := range groups {
		result = append(result, *aggregate)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].EstimatedSpendUSD == result[j].EstimatedSpendUSD {
			return result[i].Key < result[j].Key
		}
		return result[i].EstimatedSpendUSD > result[j].EstimatedSpendUSD
	})
	return result
}

// cacheInputEconomics compares the input cost recorded with caching against
// the cost of billing every input token at the uncached input rate. It uses
// the immutable rate snapshot stored on the request record.
func cacheInputEconomics(record usage.Record) (noCacheCost, actualCost float64, ok bool) {
	if record.PricingStatus != usage.PricingPriced || record.InputRatePerMillion < 0 || record.CachedInputRatePerMillion < 0 || record.CacheWriteRatePerMillion < 0 {
		return 0, 0, false
	}
	input := max(int64(0), record.InputTokens)
	cached := min(input, max(int64(0), record.CachedInputTokens))
	written := min(input-cached, max(int64(0), record.CacheWriteInputTokens))
	plain := input - cached - written
	noCacheCost = float64(input) * record.InputRatePerMillion / 1_000_000
	actualCost = (float64(plain)*record.InputRatePerMillion +
		float64(cached)*record.CachedInputRatePerMillion +
		float64(written)*record.CacheWriteRatePerMillion) / 1_000_000
	return noCacheCost, actualCost, true
}

// safeCSVText prefixes spreadsheet formula-leading text so opening an
// exported report cannot evaluate provider-controlled metadata as a formula.
func safeCSVText(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n\ufeff")
	if trimmed == "" {
		return value
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + value
	default:
		return value
	}
}

// ExportCSV writes one row per provider request attempt. Prompt and response
// contents are intentionally never exported.
func (s *Service) ExportCSV(ctx context.Context, filter usage.Filter, writer io.Writer) error {
	_, err := s.ExportCSVWithLimit(ctx, filter, writer, 0)
	return err
}

// ExportCSVWithLimit exports at most maxRecords. A zero limit preserves the
// legacy unlimited behavior; callers exposing exports to a UI should always
// supply an explicit bound. It returns the number of exported records.
func (s *Service) ExportCSVWithLimit(
	ctx context.Context,
	filter usage.Filter,
	writer io.Writer,
	maxRecords int,
) (int, error) {
	if s == nil || s.repository == nil {
		return 0, fmt.Errorf("usage storage is unavailable")
	}
	if maxRecords < 0 {
		return 0, fmt.Errorf("maximum record count cannot be negative")
	}
	if err := s.flushPending(ctx); err != nil {
		return 0, err
	}
	if maxRecords > 0 {
		filter.Limit = maxRecords + 1
	}
	records, err := s.repository.Query(ctx, filter)
	if err != nil {
		return 0, err
	}
	if maxRecords > 0 && len(records) > maxRecords {
		return 0, fmt.Errorf("%w: narrow the date range or filters (maximum %d records)", ErrExportRecordLimitExceeded, maxRecords)
	}
	csvWriter := csv.NewWriter(writer)
	if err := csvWriter.Write([]string{
		"created_at", "provider", "model", "session_id", "task_id", "run_id", "attempt",
		"input_tokens", "output_tokens", "cached_input_tokens", "cache_write_input_tokens",
		"reasoning_tokens", "total_tokens", "estimated_cost_usd", "currency", "pricing_status",
		"pricing_version", "input_rate_per_million", "output_rate_per_million",
		"cached_input_rate_per_million", "cache_write_rate_per_million",
		"no_cache_input_cost_usd", "actual_input_cost_usd", "cache_savings_usd",
		"succeeded", "error_type", "duration_millis",
	}); err != nil {
		return 0, err
	}
	for _, record := range records {
		amount := ""
		if record.EstimatedCostUSD != nil {
			amount = strconv.FormatFloat(*record.EstimatedCostUSD, 'f', -1, 64)
		}
		rates := []string{"", "", "", ""}
		if record.PricingStatus == usage.PricingPriced {
			rates = []string{
				strconv.FormatFloat(record.InputRatePerMillion, 'f', -1, 64),
				strconv.FormatFloat(record.OutputRatePerMillion, 'f', -1, 64),
				strconv.FormatFloat(record.CachedInputRatePerMillion, 'f', -1, 64),
				strconv.FormatFloat(record.CacheWriteRatePerMillion, 'f', -1, 64),
			}
		}
		noCacheCost, actualCacheCost, hasCacheCost := cacheInputEconomics(record)
		cacheCosts := []string{"", "", ""}
		if hasCacheCost {
			cacheCosts = []string{
				strconv.FormatFloat(noCacheCost, 'f', -1, 64),
				strconv.FormatFloat(actualCacheCost, 'f', -1, 64),
				strconv.FormatFloat(noCacheCost-actualCacheCost, 'f', -1, 64),
			}
		}
		row := []string{
			record.CreatedAt.Format(time.RFC3339Nano), safeCSVText(record.Provider), safeCSVText(record.Model),
			safeCSVText(record.SessionID), safeCSVText(record.TaskID), safeCSVText(record.RunID), strconv.Itoa(record.Attempt),
			strconv.FormatInt(record.InputTokens, 10), strconv.FormatInt(record.OutputTokens, 10),
			strconv.FormatInt(record.CachedInputTokens, 10), strconv.FormatInt(record.CacheWriteInputTokens, 10),
			strconv.FormatInt(record.ReasoningTokens, 10), strconv.FormatInt(record.TotalTokens, 10),
			amount, safeCSVText(record.Currency), safeCSVText(record.PricingStatus), safeCSVText(record.PricingVersion),
			rates[0], rates[1], rates[2], rates[3],
			cacheCosts[0], cacheCosts[1], cacheCosts[2],
			strconv.FormatBool(record.Succeeded), safeCSVText(record.ErrorType), strconv.FormatInt(record.DurationMillis, 10),
		}
		if err := csvWriter.Write(row); err != nil {
			return 0, err
		}
	}
	csvWriter.Flush()
	if err := csvWriter.Error(); err != nil {
		return 0, err
	}
	return len(records), nil
}
