package usage

import (
	"context"
	"log/slog"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

// CaptureRequest persists one request attempt. Storage failures are diagnostic
// only and must never fail the associated model request or agent turn.
func CaptureRequest(ctx context.Context, capture Capture, provider, model, runID string, attempt int, metrics ModelUsage, started, ended time.Time, succeeded bool, callErr error) {
	if capture.Recorder == nil {
		return
	}
	var estimate Estimate
	if capture.NoCharge || isLocalProvider(provider) {
		zero := 0.0
		estimate = Estimate{AmountUSD: &zero, Status: PricingNoCharge, Currency: CurrencyUSD, Version: "local-zero"}
	} else if capture.Estimator != nil {
		// Pricing is selected at request start so a rate change during a long
		// generation does not retroactively change the rate for that request.
		estimate = capture.Estimator.Estimate(provider, model, metrics, started)
	} else {
		estimate = Estimate{Status: PricingUsageUnavailable, Currency: CurrencyUSD}
	}
	record, err := NewRecord(ctx, provider, model, runID, attempt, metrics, estimate, started, ended, succeeded, callErr)
	if err != nil {
		slog.Warn("could not create model usage record", "error_type", "record_initialization")
		return
	}
	if err := capture.Recorder.Record(ctx, record); err != nil {
		slog.Warn("could not queue model usage record", "provider", provider, "model", model, "error", err)
	}
}

// MetricsFromUsage converts Agentic's normalized per-request usage into the
// Coder usage representation. Reasoning tokens are already included in output.
func MetricsFromUsage(value *agentic.Usage) ModelUsage {
	if value == nil {
		return ModelUsage{}
	}
	return ModelUsage{
		InputTokens:           int64(value.PromptTokens),
		OutputTokens:          int64(value.CompletionTokens),
		CachedInputTokens:     int64(value.CacheReadTokens),
		CacheWriteInputTokens: int64(value.CacheCreationTokens),
		ReasoningTokens:       int64(value.ReasoningTokens),
		TotalTokens:           int64(value.TotalTokens),
	}
}

func isLocalProvider(provider string) bool {
	switch provider {
	case "lm_studio", "ollama":
		return true
	default:
		return false
	}
}
