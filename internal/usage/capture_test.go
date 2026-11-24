package usage

import (
	"context"
	"sync"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

type captureTestRecorder struct {
	mu      sync.Mutex
	records []Record
}

func (r *captureTestRecorder) Record(_ context.Context, record Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, record)
	return nil
}

func (r *captureTestRecorder) first() (Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.records) == 0 {
		return Record{}, false
	}
	return r.records[0], true
}

type captureTestEstimator struct {
	at time.Time
}

func (e *captureTestEstimator) Estimate(_, _ string, _ ModelUsage, at time.Time) Estimate {
	e.at = at
	amount := 0.001
	return Estimate{AmountUSD: &amount, Status: PricingPriced, Currency: CurrencyUSD, Version: "test"}
}

func TestMetricsFromUsagePreservesCacheAndReasoningBreakdown(t *testing.T) {
	metrics := MetricsFromUsage(&agentic.Usage{
		PromptTokens: 100, CompletionTokens: 40, TotalTokens: 140,
		CacheReadTokens: 20, CacheCreationTokens: 10, ReasoningTokens: 15,
	})
	if metrics.InputTokens != 100 || metrics.OutputTokens != 40 || metrics.TotalTokens != 140 {
		t.Fatalf("core usage metrics = %#v", metrics)
	}
	if metrics.CachedInputTokens != 20 || metrics.CacheWriteInputTokens != 10 || metrics.ReasoningTokens != 15 {
		t.Fatalf("provider-specific usage metrics = %#v", metrics)
	}
}

func TestCaptureRequestUsesRequestStartForPricingAndUsageTimestamp(t *testing.T) {
	started := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	ended := started.Add(2 * time.Minute)
	recorder := &captureTestRecorder{}
	estimator := &captureTestEstimator{}
	ctx := WithRunID(WithTaskID(context.Background(), "task-123"), "run-context-1")

	CaptureRequest(ctx, Capture{Recorder: recorder, Estimator: estimator}, "openai", "gpt-test", "", 2,
		ModelUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}, started, ended, true, nil)

	record, ok := recorder.first()
	if !ok {
		t.Fatal("expected usage record")
	}
	if !estimator.at.Equal(started) {
		t.Fatalf("pricing timestamp = %s, want request start %s", estimator.at, started)
	}
	if !record.CreatedAt.Equal(started) || record.TaskID != "task-123" || record.RunID != "run-context-1" || record.Attempt != 2 || record.DurationMillis != 120000 {
		t.Fatalf("record metadata = %#v", record)
	}
	if record.EstimatedCostUSD == nil || *record.EstimatedCostUSD != 0.001 || record.PricingVersion != "test" {
		t.Fatalf("pricing snapshot = %#v", record)
	}
}

func TestCaptureRequestMarksOpenAICompatibleLocalEndpointAsNoCharge(t *testing.T) {
	started := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	recorder := &captureTestRecorder{}
	estimator := &captureTestEstimator{}
	CaptureRequest(context.Background(), Capture{Recorder: recorder, Estimator: estimator, NoCharge: true},
		"openai_compatible", "local-model", "", 1,
		ModelUsage{InputTokens: 10, TotalTokens: 10}, started, started.Add(time.Second), true, nil)
	record, ok := recorder.first()
	if !ok {
		t.Fatal("expected usage record")
	}
	if estimator.at != (time.Time{}) {
		t.Fatalf("cloud estimator called for local model at %s", estimator.at)
	}
	if record.PricingStatus != PricingNoCharge || record.EstimatedCostUSD == nil || *record.EstimatedCostUSD != 0 {
		t.Fatalf("local model pricing = %#v", record)
	}
}
