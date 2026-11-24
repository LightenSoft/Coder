package cost

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ubpat16/coder/internal/usage"
)

// ModelPricing contains USD rates per one million tokens. EffectiveFrom is
// inclusive; the next matching version supersedes it for later requests.
type ModelPricing struct {
	Provider                  string    `toml:"provider"`
	Model                     string    `toml:"model"`
	Version                   string    `toml:"version"`
	EffectiveFrom             time.Time `toml:"effective_from"`
	InputPerMillion           float64   `toml:"input_per_million"`
	OutputPerMillion          float64   `toml:"output_per_million"`
	CachedInputPerMillion     *float64  `toml:"cached_input_per_million"`
	CacheWriteInputPerMillion *float64  `toml:"cache_write_input_per_million"`
}

type pricingFile struct {
	Models []ModelPricing `toml:"models"`
}

type Registry struct {
	models []ModelPricing
}

func NewRegistry(models []ModelPricing) (*Registry, error) {
	copy := append([]ModelPricing(nil), models...)
	seen := make(map[string]struct{}, len(copy))
	for i := range copy {
		p := &copy[i]
		if p.CachedInputPerMillion != nil {
			value := *p.CachedInputPerMillion
			p.CachedInputPerMillion = &value
		}
		if p.CacheWriteInputPerMillion != nil {
			value := *p.CacheWriteInputPerMillion
			p.CacheWriteInputPerMillion = &value
		}
		p.Provider = strings.TrimSpace(strings.ToLower(p.Provider))
		p.Model = strings.TrimSpace(p.Model)
		if p.Provider == "" || p.Model == "" {
			return nil, fmt.Errorf("pricing entry %d requires provider and model", i+1)
		}
		if p.InputPerMillion < 0 || p.OutputPerMillion < 0 || !finite(p.InputPerMillion) || !finite(p.OutputPerMillion) {
			return nil, fmt.Errorf("pricing entry %d has invalid input/output rates", i+1)
		}
		if p.CachedInputPerMillion != nil && (*p.CachedInputPerMillion < 0 || !finite(*p.CachedInputPerMillion)) {
			return nil, fmt.Errorf("pricing entry %d has invalid cached input rate", i+1)
		}
		if p.CacheWriteInputPerMillion != nil && (*p.CacheWriteInputPerMillion < 0 || !finite(*p.CacheWriteInputPerMillion)) {
			return nil, fmt.Errorf("pricing entry %d has invalid cache-write rate", i+1)
		}
		if p.EffectiveFrom.IsZero() {
			p.EffectiveFrom = time.Unix(0, 0).UTC()
		} else {
			p.EffectiveFrom = p.EffectiveFrom.UTC()
		}
		key := p.Provider + "\x00" + p.Model + "\x00" + p.EffectiveFrom.Format(time.RFC3339Nano)
		if _, exists := seen[key]; exists {
			return nil, fmt.Errorf("pricing entry %d duplicates provider/model/effective_from", i+1)
		}
		seen[key] = struct{}{}
		if p.Version == "" {
			p.Version = p.EffectiveFrom.UTC().Format("2006-01-02")
		}
	}
	return &Registry{models: copy}, nil
}

// LoadRegistry loads manually maintained prices. A missing file is created
// with a commented template and produces an empty registry, not zero prices.
func LoadRegistry(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create pricing directory: %w", err)
		}
		if writeErr := os.WriteFile(path, []byte(pricingTemplate), 0o600); writeErr != nil {
			return nil, fmt.Errorf("create pricing template: %w", writeErr)
		}
		return NewRegistry(nil)
	}
	if err != nil {
		return nil, fmt.Errorf("read pricing registry: %w", err)
	}
	var file pricingFile
	if _, err := toml.Decode(string(data), &file); err != nil {
		return nil, fmt.Errorf("decode pricing registry %q: %w", path, err)
	}
	return NewRegistry(file.Models)
}

func (r *Registry) Resolve(provider, model string, at time.Time) (ModelPricing, bool) {
	if r == nil {
		return ModelPricing{}, false
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	model = strings.TrimSpace(model)
	var selected ModelPricing
	found := false
	for _, candidate := range r.models {
		if candidate.Provider != provider || candidate.Model != model || candidate.EffectiveFrom.After(at) {
			continue
		}
		if !found || candidate.EffectiveFrom.After(selected.EffectiveFrom) {
			selected = candidate
			found = true
		}
	}
	if selected.CachedInputPerMillion != nil {
		value := *selected.CachedInputPerMillion
		selected.CachedInputPerMillion = &value
	}
	if selected.CacheWriteInputPerMillion != nil {
		value := *selected.CacheWriteInputPerMillion
		selected.CacheWriteInputPerMillion = &value
	}
	return selected, found
}

type Calculator struct {
	registry *Registry
}

func NewCalculator(registry *Registry) *Calculator { return &Calculator{registry: registry} }

func (c *Calculator) Estimate(provider, model string, metrics usage.ModelUsage, at time.Time) usage.Estimate {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "lm_studio" || provider == "ollama" {
		zero := 0.0
		return usage.Estimate{AmountUSD: &zero, Status: usage.PricingNoCharge, Currency: usage.CurrencyUSD, Version: "local-zero"}
	}
	if metrics.TotalTokens <= 0 && metrics.InputTokens <= 0 && metrics.OutputTokens <= 0 {
		return usage.Estimate{Status: usage.PricingUsageUnavailable, Currency: usage.CurrencyUSD}
	}
	pricing, ok := c.registry.Resolve(provider, model, at)
	if !ok {
		return usage.Estimate{Status: usage.PricingUnknown, Currency: usage.CurrencyUSD}
	}
	cachedRate := pricing.InputPerMillion
	if pricing.CachedInputPerMillion != nil {
		cachedRate = *pricing.CachedInputPerMillion
	}
	writeRate := pricing.InputPerMillion
	if pricing.CacheWriteInputPerMillion != nil {
		writeRate = *pricing.CacheWriteInputPerMillion
	}
	input := max(int64(0), metrics.InputTokens)
	cached := min(input, max(int64(0), metrics.CachedInputTokens))
	written := min(input-cached, max(int64(0), metrics.CacheWriteInputTokens))
	plainInput := input - cached - written
	cost := (float64(plainInput)*pricing.InputPerMillion +
		float64(cached)*cachedRate +
		float64(written)*writeRate +
		float64(max(int64(0), metrics.OutputTokens))*pricing.OutputPerMillion) / 1_000_000
	return usage.Estimate{
		AmountUSD: &cost, Status: usage.PricingPriced, Currency: usage.CurrencyUSD,
		Version: pricing.Version, InputRatePerMillion: pricing.InputPerMillion,
		OutputRatePerMillion: pricing.OutputPerMillion,
		CachedRatePerMillion: cachedRate, CacheWriteRatePerMillion: writeRate,
	}
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

const pricingTemplate = `# Coder model pricing registry
# Rates are USD per 1,000,000 tokens. Keep separate entries when prices change;
# EffectiveFrom is inclusive and historical requests retain their stored rates.
# Cached and cache-write rates are optional; omitted rates fall back to input price.
# Unknown models remain unpriced rather than being reported as $0.
#
# [[models]]
# provider = "openai"
# model = "replace-with-exact-model-id"
# version = "2026-11-23"
# effective_from = 2026-11-23T00:00:00Z
# input_per_million = 0.0
# output_per_million = 0.0
# cached_input_per_million = 0.0
# cache_write_input_per_million = 0.0
`
