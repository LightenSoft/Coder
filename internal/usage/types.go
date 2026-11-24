package usage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/ubpat16/coder/internal/session"
)

const CurrencyUSD = "USD"

const (
	PricingPriced           = "priced"
	PricingNoCharge         = "no_charge"
	PricingUnknown          = "unknown_pricing"
	PricingUsageUnavailable = "usage_unavailable"
)

// ModelUsage is the provider-neutral token breakdown for one provider request.
// Cached and cache-write tokens are included in InputTokens, not added to it.
type ModelUsage struct {
	InputTokens           int64
	OutputTokens          int64
	CachedInputTokens     int64
	CacheWriteInputTokens int64
	ReasoningTokens       int64
	TotalTokens           int64
}

// Record is an immutable snapshot of one provider request attempt. Pricing
// rates and versions are stored with the estimate so later price changes do
// not rewrite historical spend.
type Record struct {
	ID        string
	Provider  string
	Model     string
	SessionID string
	TaskID    string
	RunID     string
	Attempt   int

	ModelUsage

	EstimatedCostUSD          *float64
	Currency                  string
	PricingStatus             string
	PricingVersion            string
	InputRatePerMillion       float64
	OutputRatePerMillion      float64
	CachedInputRatePerMillion float64
	CacheWriteRatePerMillion  float64

	Succeeded      bool
	ErrorType      string
	DurationMillis int64
	CreatedAt      time.Time
}

// Filter bounds a usage query. Until is exclusive.
type Filter struct {
	From      time.Time
	Until     time.Time
	Provider  string
	Model     string
	SessionID string
	TaskID    string
	Limit     int
}

// Repository is the persistence contract used by the capture and reporting
// layers. Implementations must be safe for concurrent callers.
type Repository interface {
	Record(context.Context, Record) error
	Query(context.Context, Filter) ([]Record, error)
}

// Recorder is intentionally a narrow best-effort write interface. The
// application supplies an asynchronous implementation so provider requests
// never wait for disk I/O.
type Recorder interface {
	Record(context.Context, Record) error
}

// Estimate contains the pricing snapshot for a request. A nil amount means
// the cost is unknown; it must never be displayed as zero.
type Estimate struct {
	AmountUSD                *float64
	Status                   string
	Currency                 string
	Version                  string
	InputRatePerMillion      float64
	OutputRatePerMillion     float64
	CachedRatePerMillion     float64
	CacheWriteRatePerMillion float64
}

// Estimator resolves the price applicable at the request timestamp.
type Estimator interface {
	Estimate(provider, model string, usage ModelUsage, at time.Time) Estimate
}

// Capture configures request-level usage capture at the provider retry boundary.
type Capture struct {
	Recorder  Recorder
	Estimator Estimator
	// NoCharge marks an explicitly local endpoint, even when it speaks an
	// OpenAI-compatible protocol. The provider identity remains unchanged.
	NoCharge bool
}

// WithTaskID associates the currently executing durable plan task with model
// requests. It is separate from Agentic's run identifier and is optional.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	return context.WithValue(ctx, taskIDContextKey{}, taskID)
}

type taskIDContextKey struct{}

type runIDContextKey struct{}

// WithRunID correlates all provider attempts belonging to one user turn.
func WithRunID(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, runIDContextKey{}, runID)
}

func RunIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	runID, _ := ctx.Value(runIDContextKey{}).(string)
	return runID
}

func TaskIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	taskID, _ := ctx.Value(taskIDContextKey{}).(string)
	return taskID
}

// NewRecord builds a sanitized record without copying request content or
// provider error messages into the usage database.
func NewRecord(ctx context.Context, provider, model, runID string, attempt int, metrics ModelUsage, estimate Estimate, started, ended time.Time, succeeded bool, callErr error) (Record, error) {
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return Record{}, fmt.Errorf("generate usage record id: %w", err)
	}
	id := hex.EncodeToString(idBytes)
	sessionID := ""
	if ctx != nil {
		sessionID, _ = session.IDFromContext(ctx)
	}
	if runID == "" {
		runID = RunIDFromContext(ctx)
	}
	errorType := ""
	if callErr != nil {
		errorType = fmt.Sprintf("%T", callErr)
	}
	record := Record{
		ID: id, Provider: provider, Model: model, SessionID: sessionID,
		TaskID: TaskIDFromContext(ctx), RunID: runID, Attempt: attempt,
		ModelUsage: metrics, EstimatedCostUSD: estimate.AmountUSD,
		Currency: estimate.Currency, PricingStatus: estimate.Status,
		PricingVersion:            estimate.Version,
		InputRatePerMillion:       estimate.InputRatePerMillion,
		OutputRatePerMillion:      estimate.OutputRatePerMillion,
		CachedInputRatePerMillion: estimate.CachedRatePerMillion,
		CacheWriteRatePerMillion:  estimate.CacheWriteRatePerMillion,
		Succeeded:                 succeeded, ErrorType: errorType,
		DurationMillis: max(0, ended.Sub(started).Milliseconds()),
		CreatedAt:      started.UTC(),
	}
	return record, nil
}
