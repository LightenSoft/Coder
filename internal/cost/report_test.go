package cost

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/usage"
)

type memoryUsageRepository struct{ records []usage.Record }

func (r memoryUsageRepository) Record(context.Context, usage.Record) error { return nil }
func (r memoryUsageRepository) Query(_ context.Context, _ usage.Filter) ([]usage.Record, error) {
	return append([]usage.Record(nil), r.records...), nil
}

func TestReportAggregatesRequestsAndKeepsUnknownCostsSeparate(t *testing.T) {
	known := 0.0125
	base := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	repo := memoryUsageRepository{records: []usage.Record{
		{Provider: "openai", Model: "gpt-a", SessionID: "session-a", TaskID: "task-a", ModelUsage: usage.ModelUsage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150}, EstimatedCostUSD: &known, PricingStatus: usage.PricingPriced, Succeeded: true, CreatedAt: base},
		{Provider: "openai", Model: "gpt-b", SessionID: "session-a", TaskID: "task-b", ModelUsage: usage.ModelUsage{InputTokens: 30, TotalTokens: 30}, PricingStatus: usage.PricingUnknown, Succeeded: false, CreatedAt: base.Add(time.Hour)},
	}}
	report, err := NewService(repo).Report(context.Background(), usage.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if report.Requests != 2 || report.SucceededRequests != 1 || report.FailedRequests != 1 {
		t.Fatalf("request counts = %#v", report)
	}
	if report.InputTokens != 130 || report.TotalTokens != 180 {
		t.Fatalf("token totals = input %d total %d", report.InputTokens, report.TotalTokens)
	}
	if report.EstimatedSpendUSD != known || report.UnknownPricingRequests != 1 {
		t.Fatalf("cost totals = %#v", report)
	}
	if report.TrackedTasks != 2 || report.AverageCostTasks != 1 || report.AverageTaskCostUSD != known {
		t.Fatalf("task cost summary = tracked %d priced %d average %.6f", report.TrackedTasks, report.AverageCostTasks, report.AverageTaskCostUSD)
	}
	if len(report.ByProvider) != 1 || report.ByProvider[0].Key != "openai" || report.ByProvider[0].Requests != 2 {
		t.Fatalf("provider aggregation = %#v", report.ByProvider)
	}
	if len(report.ByModel) != 2 || report.ByModel[0].Key != "openai/gpt-a" {
		t.Fatalf("model aggregation = %#v", report.ByModel)
	}
	if len(report.BySession) != 1 || report.BySession[0].Requests != 2 {
		t.Fatalf("session aggregation = %#v", report.BySession)
	}
}

func TestExportCSVContainsUsageMetadataButNotContent(t *testing.T) {
	amount := 0.0001
	repo := memoryUsageRepository{records: []usage.Record{{
		ID: "record-1", Provider: "openai", Model: "gpt-a", SessionID: "session-a", TaskID: "task-a",
		ModelUsage:       usage.ModelUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
		EstimatedCostUSD: &amount, Currency: "USD", PricingStatus: usage.PricingPriced,
		InputRatePerMillion: 1.25, OutputRatePerMillion: 3.5,
		CreatedAt: time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC),
	}}}
	var output bytes.Buffer
	if err := NewService(repo).ExportCSV(context.Background(), usage.Filter{}, &output); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	if !strings.Contains(text, "estimated_cost_usd") || !strings.Contains(text, "input_rate_per_million") || !strings.Contains(text, "cache_savings_usd") || !strings.Contains(text, "gpt-a") || !strings.Contains(text, "0.0001") || !strings.Contains(text, "1.25") {
		t.Fatalf("CSV missing usage fields: %s", text)
	}
	if strings.Contains(strings.ToLower(text), "prompt") || strings.Contains(strings.ToLower(text), "completion text") {
		t.Fatalf("CSV must not contain request or response content: %s", text)
	}
}

func TestAverageTaskCostExcludesTasksWithUnknownRequests(t *testing.T) {
	known := 0.002
	base := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	repo := memoryUsageRepository{records: []usage.Record{
		{Provider: "openai", Model: "gpt-known", TaskID: "task-known", EstimatedCostUSD: &known, PricingStatus: usage.PricingPriced, CreatedAt: base},
		{Provider: "openai", Model: "gpt-unknown", TaskID: "task-mixed", PricingStatus: usage.PricingUnknown, CreatedAt: base.Add(time.Minute)},
		{Provider: "openai", Model: "gpt-known", TaskID: "task-mixed", EstimatedCostUSD: &known, PricingStatus: usage.PricingPriced, CreatedAt: base.Add(2 * time.Minute)},
	}}
	report, err := NewService(repo).Report(context.Background(), usage.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if report.TrackedTasks != 2 || report.AverageCostTasks != 1 || report.AverageTaskCostUSD != known {
		t.Fatalf("average task cost included a partially unknown task: %#v", report)
	}
}

type orderedReportRepository struct {
	events *[]string
}

func (r orderedReportRepository) Record(context.Context, usage.Record) error { return nil }
func (r orderedReportRepository) Query(context.Context, usage.Filter) ([]usage.Record, error) {
	*r.events = append(*r.events, "query")
	return nil, nil
}

func TestReportFlushesPendingUsageBeforeQuery(t *testing.T) {
	events := []string{}
	service := NewService(orderedReportRepository{events: &events}, func(context.Context) error {
		events = append(events, "flush")
		return nil
	})
	if _, err := service.Report(context.Background(), usage.Filter{}); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0] != "flush" || events[1] != "query" {
		t.Fatalf("report operation order = %#v, want flush then query", events)
	}
}

func TestReportCalculatesNetPromptCacheSavingsFromPricingSnapshot(t *testing.T) {
	base := time.Date(2026, 11, 24, 8, 0, 0, 0, time.UTC)
	firstCost, secondCost := 0.0188, 0.006
	repo := memoryUsageRepository{records: []usage.Record{
		{
			Provider: "openrouter", Model: "anthropic/claude-sonnet-4.6", SessionID: "session-a",
			ModelUsage:       usage.ModelUsage{InputTokens: 10_000, CachedInputTokens: 4_000, CacheWriteInputTokens: 2_000, OutputTokens: 500, TotalTokens: 10_500},
			EstimatedCostUSD: &firstCost, PricingStatus: usage.PricingPriced, InputRatePerMillion: 2, CachedInputRatePerMillion: 0.2, CacheWriteRatePerMillion: 2.5,
			CreatedAt: base,
		},
		{
			Provider: "openrouter", Model: "anthropic/claude-sonnet-4.6", SessionID: "session-a",
			ModelUsage:       usage.ModelUsage{InputTokens: 2_000, CacheWriteInputTokens: 2_000, OutputTokens: 100, TotalTokens: 2_100},
			EstimatedCostUSD: &secondCost, PricingStatus: usage.PricingPriced, InputRatePerMillion: 2, CachedInputRatePerMillion: 0.2, CacheWriteRatePerMillion: 2.5,
			CreatedAt: base.Add(time.Minute),
		},
	}}
	report, err := NewService(repo).Report(context.Background(), usage.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	// First request: baseline $0.0200, cached input cost $0.0138, saving $0.0062.
	// Second request: all tokens are cache writes, adding a $0.0010 premium.
	if report.CacheReadRequests != 1 || report.CacheWriteRequests != 2 {
		t.Fatalf("cache request counts = reads %d writes %d", report.CacheReadRequests, report.CacheWriteRequests)
	}
	if report.CacheHitRate < 33.333 || report.CacheHitRate > 33.334 {
		t.Fatalf("cache hit rate = %.6f%%, want 33.333%%", report.CacheHitRate)
	}
	if report.NoCacheInputCostUSD < 0.023999 || report.NoCacheInputCostUSD > 0.024001 {
		t.Fatalf("no-cache input cost = %.8f, want 0.024", report.NoCacheInputCostUSD)
	}
	if report.ActualInputCostUSD < 0.018799 || report.ActualInputCostUSD > 0.018801 {
		t.Fatalf("actual input cost = %.8f, want 0.0188", report.ActualInputCostUSD)
	}
	if report.CacheSavingsUSD < 0.005199 || report.CacheSavingsUSD > 0.005201 {
		t.Fatalf("net cache savings = %.8f, want 0.0052", report.CacheSavingsUSD)
	}
	if len(report.ByModel) != 1 || report.ByModel[0].CacheReadRequests != 1 || report.ByModel[0].CacheWriteRequests != 2 {
		t.Fatalf("model cache aggregate = %#v", report.ByModel)
	}
}

func TestCacheInputEconomicsCanReportNegativeSavings(t *testing.T) {
	record := usage.Record{
		ModelUsage:    usage.ModelUsage{InputTokens: 10_000, CacheWriteInputTokens: 10_000},
		PricingStatus: usage.PricingPriced, InputRatePerMillion: 2, CacheWriteRatePerMillion: 2.5,
	}
	baseline, actual, ok := cacheInputEconomics(record)
	if !ok || actual <= baseline {
		t.Fatalf("cache economics baseline %.6f actual %.6f known %t; wanted cache write premium", baseline, actual, ok)
	}
}


func TestExportCSVNeutralizesSpreadsheetFormulaMetadata(t *testing.T) {
	repository := memoryUsageRepository{records: []usage.Record{{
		Provider: "=HYPERLINK(\"https://example.invalid\")",
		Model:    "+SUM(1,1)",
		SessionID: "@danger",
		TaskID:    "  =1+1",
		RunID:     "-1+1",
		PricingStatus: usage.PricingPriced,
		PricingVersion: "=pricing",
		ErrorType: "@error",
		CreatedAt: time.Now().UTC(),
	}}}
	var output bytes.Buffer
	if err := NewService(repository).ExportCSV(context.Background(), usage.Filter{}, &output); err != nil {
		t.Fatalf("ExportCSV() error = %v", err)
	}
	for _, unsafe := range []string{
		"=HYPERLINK", "+SUM", "\", "  =1+1", ",@danger,", ",-1+1,", "=pricing", "@error",
	} {
		if strings.Contains(output.String(), unsafe) {
			t.Errorf("CSV contains an unneutralized spreadsheet formula %q: %s", unsafe, output.String())
		}
	}
	for _, safe := range []string{
		"'=HYPERLINK", "'+SUM", "'  =1+1", ",'@danger,", ",'-1+1,", "'=pricing", "'@error",
	} {
		if !strings.Contains(output.String(), safe) {
			t.Errorf("CSV is missing neutralized value %q: %s", safe, output.String())
		}
	}
}

func TestExportCSVWithLimitReturnsCountAndRejectsOversizedResult(t *testing.T) {
	repository := memoryUsageRepository{records: []usage.Record{
		{Provider: "openai", Model: "one", CreatedAt: time.Now().UTC()},
		{Provider: "openai", Model: "two", CreatedAt: time.Now().UTC()},
	}}
	var output bytes.Buffer
	count, err := NewService(repository).ExportCSVWithLimit(context.Background(), usage.Filter{}, &output, 2)
	if err != nil || count != 2 {
		t.Fatalf("ExportCSVWithLimit() count=%d error=%v, want 2 rows", count, err)
	}
	output.Reset()
	_, err = NewService(repository).ExportCSVWithLimit(context.Background(), usage.Filter{}, &output, 1)
	if !errors.Is(err, ErrExportRecordLimitExceeded) {
		t.Fatalf("ExportCSVWithLimit() error = %v, want record limit exceeded", err)
	}
	if output.Len() != 0 {
		t.Fatalf("oversized CSV unexpectedly wrote %d bytes", output.Len())
	}
}
