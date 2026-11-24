package cost

import (
	"math"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/usage"
)

func TestCalculatorUsesEffectiveVersionAndSeparateCacheRates(t *testing.T) {
	cachedRate := 0.1
	writeRate := 0.5
	registry, err := NewRegistry([]ModelPricing{
		{
			Provider: "openai", Model: "gpt-example", Version: "v1",
			EffectiveFrom:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			InputPerMillion: 1, OutputPerMillion: 3,
			CachedInputPerMillion: &cachedRate, CacheWriteInputPerMillion: &writeRate,
		},
		{
			Provider: "openai", Model: "gpt-example", Version: "v2",
			EffectiveFrom:   time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			InputPerMillion: 2, OutputPerMillion: 4,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	calculator := NewCalculator(registry)
	metrics := usage.ModelUsage{
		InputTokens: 100, OutputTokens: 50,
		CachedInputTokens: 20, CacheWriteInputTokens: 10,
		ReasoningTokens: 25, TotalTokens: 150,
	}

	oldEstimate := calculator.Estimate("openai", "gpt-example", metrics, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC))
	if oldEstimate.Status != usage.PricingPriced || oldEstimate.Version != "v1" || oldEstimate.AmountUSD == nil {
		t.Fatalf("old pricing resolution = %#v", oldEstimate)
	}
	// 70 plain input * $1 + 20 cached * $0.10 + 10 cache-write * $0.50
	// + 50 output * $3 = $227 per million tokens.
	if math.Abs(*oldEstimate.AmountUSD-0.000227) > 1e-12 {
		t.Fatalf("old estimate = %.12f, want 0.000227", *oldEstimate.AmountUSD)
	}

	newEstimate := calculator.Estimate("openai", "gpt-example", metrics, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if newEstimate.Status != usage.PricingPriced || newEstimate.Version != "v2" {
		t.Fatalf("new pricing resolution = %#v", newEstimate)
	}
	if newEstimate.AmountUSD == nil || *newEstimate.AmountUSD <= *oldEstimate.AmountUSD {
		t.Fatalf("new estimate should reflect the higher rates: %#v", newEstimate)
	}
}

func TestCalculatorClampsCacheUsageToProviderInputTotal(t *testing.T) {
	cachedRate, writeRate := 0.1, 0.5
	registry, err := NewRegistry([]ModelPricing{{
		Provider: "openrouter", Model: "anthropic/claude", InputPerMillion: 1, OutputPerMillion: 2,
		CachedInputPerMillion: &cachedRate, CacheWriteInputPerMillion: &writeRate,
	}})
	if err != nil {
		t.Fatal(err)
	}
	estimate := NewCalculator(registry).Estimate("openrouter", "anthropic/claude", usage.ModelUsage{
		InputTokens: 100, CachedInputTokens: 90, CacheWriteInputTokens: 50,
	}, time.Now())
	if estimate.AmountUSD == nil {
		t.Fatalf("estimate amount is nil: %#v", estimate)
	}
	// Cache reads consume 90 of 100 input tokens; only the remaining 10 can
	// be cache writes, even if a provider reports inconsistent overlapping data.
	want := (90*0.1 + 10*0.5) / 1_000_000
	if math.Abs(*estimate.AmountUSD-want) > 1e-12 {
		t.Fatalf("estimate = %.12f, want %.12f", *estimate.AmountUSD, want)
	}
}

func TestCalculatorNeverTreatsUnknownCloudModelAsFree(t *testing.T) {
	registry, err := NewRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	estimate := NewCalculator(registry).Estimate("openai", "unlisted-model", usage.ModelUsage{InputTokens: 10}, time.Now())
	if estimate.Status != usage.PricingUnknown || estimate.AmountUSD != nil {
		t.Fatalf("unknown model estimate = %#v, want unknown with nil amount", estimate)
	}
}

func TestCalculatorMarksLocalModelsNoCharge(t *testing.T) {
	estimate := NewCalculator(nil).Estimate("ollama", "llama", usage.ModelUsage{InputTokens: 10}, time.Now())
	if estimate.Status != usage.PricingNoCharge || estimate.AmountUSD == nil || *estimate.AmountUSD != 0 {
		t.Fatalf("local model estimate = %#v", estimate)
	}
}

func TestRegistryRejectsDuplicateEffectiveVersions(t *testing.T) {
	effective := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	_, err := NewRegistry([]ModelPricing{
		{Provider: "openai", Model: "gpt-test", EffectiveFrom: effective, InputPerMillion: 1, OutputPerMillion: 2},
		{Provider: "OPENAI", Model: "gpt-test", EffectiveFrom: effective.In(time.FixedZone("offset", 3600)), InputPerMillion: 3, OutputPerMillion: 4},
	})
	if err == nil {
		t.Fatal("duplicate provider/model/effective_from entries should be rejected")
	}
}

func TestRegistryCopiesOptionalRates(t *testing.T) {
	cached := 0.25
	registry, err := NewRegistry([]ModelPricing{{
		Provider: "openai", Model: "gpt-test", InputPerMillion: 1, OutputPerMillion: 2,
		CachedInputPerMillion: &cached,
	}})
	if err != nil {
		t.Fatal(err)
	}
	cached = 999
	pricing, ok := registry.Resolve("openai", "gpt-test", time.Now())
	if !ok || pricing.CachedInputPerMillion == nil || *pricing.CachedInputPerMillion != 0.25 {
		t.Fatalf("registry pricing changed through caller-owned pointer: %#v", pricing)
	}
}
