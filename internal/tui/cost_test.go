package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/cost"
	"github.com/ubpat16/coder/internal/usage"
)

type costCommandRepository struct {
	filter usage.Filter
}

func (r *costCommandRepository) Record(context.Context, usage.Record) error { return nil }
func (r *costCommandRepository) Query(_ context.Context, filter usage.Filter) ([]usage.Record, error) {
	r.filter = filter
	return nil, nil
}

func runCostCommand(t *testing.T, model *Model, args []string) costReportMsg {
	t.Helper()
	cmd := model.handleCostCommand(args)
	if cmd == nil {
		t.Fatal("expected a cost report command")
	}
	raw := cmd()
	msg, ok := raw.(costReportMsg)
	if !ok {
		t.Fatalf("command message type = %T, want costReportMsg", raw)
	}
	return msg
}

func TestCostCommandDefaultsToCurrentSession(t *testing.T) {
	repository := &costCommandRepository{}
	model := New(Options{SessionID: "session-current", CostService: cost.NewService(repository)})

	msg := runCostCommand(t, model, nil)
	if msg.err != nil {
		t.Fatalf("cost report error = %v", msg.err)
	}
	if msg.report.Filter.SessionID != "session-current" {
		t.Fatalf("default session filter = %q", msg.report.Filter.SessionID)
	}
	if repository.filter.SessionID != "session-current" {
		t.Fatalf("repository session filter = %q", repository.filter.SessionID)
	}
}

func TestCostCommandParsesGlobalDateAndDimensionFilters(t *testing.T) {
	repository := &costCommandRepository{}
	model := New(Options{SessionID: "session-current", CostService: cost.NewService(repository)})

	msg := runCostCommand(t, model, []string{
		"tasks", "--from=2026-11-01", "--to", "2026-11-23",
		"--provider", "openai", "--model", "gpt-test", "--task", "task-123",
	})
	if msg.err != nil {
		t.Fatalf("cost report error = %v", msg.err)
	}
	filter := msg.report.Filter
	wantFrom := time.Date(2026, 11, 1, 0, 0, 0, 0, time.Local)
	wantUntil := time.Date(2026, 11, 24, 0, 0, 0, 0, time.Local)
	if !filter.From.Equal(wantFrom) || !filter.Until.Equal(wantUntil) {
		t.Fatalf("date filter = %s..%s, want %s..%s", filter.From, filter.Until, wantFrom, wantUntil)
	}
	if filter.Provider != "openai" || filter.Model != "gpt-test" || filter.TaskID != "task-123" {
		t.Fatalf("dimension filters = %#v", filter)
	}
	if filter.SessionID != "" {
		t.Fatalf("global task report unexpectedly scoped to session %q", filter.SessionID)
	}
	if msg.dimension != "task" {
		t.Fatalf("report dimension = %q, want task", msg.dimension)
	}
}

func TestCostCommandRejectsInvalidDateRange(t *testing.T) {
	model := New(Options{SessionID: "session-current", CostService: cost.NewService(&costCommandRepository{})})
	if cmd := model.handleCostCommand([]string{"--from", "2026-11-24", "--to", "2026-11-23"}); cmd != nil {
		t.Fatal("invalid date range should not start a report")
	}
}

func TestCostExplorerDoesNotDisplayUnknownPricingAsZero(t *testing.T) {
	model := New(Options{SessionID: "session-current"})
	model.costDimension = "model"
	model.costReport = &cost.Report{
		Requests:               1,
		UnknownPricingRequests: 1,
		ByModel: []cost.Aggregate{{
			Key: "openai/unpriced-model", Requests: 1, TotalTokens: 100,
			UnknownPricingRequests: 1,
		}},
	}
	view := model.costExplorerView()
	if !strings.Contains(view, "unknown") || !strings.Contains(view, "1 unpriced") {
		t.Fatalf("Cost Explorer should identify unknown pricing: %s", view)
	}
	if strings.Contains(view, "unpriced-model") && strings.Contains(view, "tokens  $0.000000") {
		t.Fatalf("unknown model pricing was presented as zero: %s", view)
	}
}

func TestCostProvidersCommandUsesProviderDimension(t *testing.T) {
	repository := &costCommandRepository{}
	model := New(Options{SessionID: "session-current", CostService: cost.NewService(repository)})
	msg := runCostCommand(t, model, []string{"providers"})
	if msg.err != nil {
		t.Fatalf("cost report error = %v", msg.err)
	}
	if msg.dimension != "provider" || msg.report.Filter.SessionID != "" {
		t.Fatalf("provider report = dimension %q, filter %#v", msg.dimension, msg.report.Filter)
	}
}

func TestCostCacheCommandUsesGlobalCacheDimension(t *testing.T) {
	repository := &costCommandRepository{}
	model := New(Options{SessionID: "session-current", CostService: cost.NewService(repository)})
	msg := runCostCommand(t, model, []string{"cache"})
	if msg.err != nil {
		t.Fatalf("cost report error = %v", msg.err)
	}
	if msg.dimension != "cache" || msg.report.Filter.SessionID != "" || repository.filter.SessionID != "" {
		t.Fatalf("cache report = dimension %q, filter %#v", msg.dimension, msg.report.Filter)
	}
}

func TestCostExplorerShowsCacheSavingsAndWritePremiums(t *testing.T) {
	model := New(Options{SessionID: "session-current"})
	model.costDimension = "cache"
	model.costReport = &cost.Report{
		Requests: 2, InputTokens: 10_000, CachedInputTokens: 4_000, CacheWriteInputTokens: 2_000,
		CacheReadRequests: 1, CacheWriteRequests: 2, CacheHitRate: 40,
		NoCacheInputCostUSD: 0.02, ActualInputCostUSD: 0.0138, CacheSavingsUSD: 0.0062, CacheSavingsKnownRequests: 1,
		ByModel: []cost.Aggregate{{Key: "openrouter/anthropic/claude", InputTokens: 10_000, CachedInputTokens: 4_000, CacheWriteInputTokens: 2_000, KnownCostRequests: 1, CacheSavingsUSD: 0.0062}},
	}
	view := model.costExplorerView()
	for _, expected := range []string{"PROMPT CACHE PERFORMANCE", "40.00%", "Net estimated cache savings", "CACHE PERFORMANCE BY MODEL", "$0.006200"} {
		if !strings.Contains(view, expected) {
			t.Fatalf("cache explorer view missing %q: %s", expected, view)
		}
	}
}
