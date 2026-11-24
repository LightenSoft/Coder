package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ubpat16/coder/internal/usage"
)

const usageSchema = `
CREATE TABLE IF NOT EXISTS model_usage (
    id TEXT PRIMARY KEY,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    task_id TEXT NOT NULL DEFAULT '',
    run_id TEXT NOT NULL DEFAULT '',
    attempt INTEGER NOT NULL DEFAULT 1,
    input_tokens INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    cached_input_tokens INTEGER NOT NULL DEFAULT 0,
    cache_write_input_tokens INTEGER NOT NULL DEFAULT 0,
    reasoning_tokens INTEGER NOT NULL DEFAULT 0,
    total_tokens INTEGER NOT NULL DEFAULT 0,
    estimated_cost_usd REAL NULL,
    currency TEXT NOT NULL DEFAULT 'USD',
    pricing_status TEXT NOT NULL,
    pricing_version TEXT NOT NULL DEFAULT '',
    input_rate_per_million REAL NOT NULL DEFAULT 0,
    output_rate_per_million REAL NOT NULL DEFAULT 0,
    cached_input_rate_per_million REAL NOT NULL DEFAULT 0,
    cache_write_rate_per_million REAL NOT NULL DEFAULT 0,
    succeeded INTEGER NOT NULL DEFAULT 0,
    error_type TEXT NOT NULL DEFAULT '',
    duration_millis INTEGER NOT NULL DEFAULT 0,
    created_at_ns INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_model_usage_created_at ON model_usage(created_at_ns);
CREATE INDEX IF NOT EXISTS idx_model_usage_provider_model_created ON model_usage(provider, model, created_at_ns);
CREATE INDEX IF NOT EXISTS idx_model_usage_session_created ON model_usage(session_id, created_at_ns);
CREATE INDEX IF NOT EXISTS idx_model_usage_task_created ON model_usage(task_id, created_at_ns);
`

// SQLiteUsageStore is a local, workspace-independent usage repository. It
// stores only usage metadata and never stores prompts, completions or tool data.
type SQLiteUsageStore struct {
	db *sql.DB
}

func NewSQLiteUsageStore(path string) (*SQLiteUsageStore, error) {
	if path == "" {
		return nil, fmt.Errorf("usage database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create usage database directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create usage database file: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("secure usage database file: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("close usage database file: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open usage database: %w", err)
	}
	// A single connection keeps connection-scoped SQLite pragmas consistent
	// and is sufficient for this small local write/read workload.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	for _, pragma := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=NORMAL", "PRAGMA busy_timeout=5000"} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("configure usage database (%s): %w", pragma, err)
		}
	}
	if _, err := db.Exec(usageSchema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize usage database schema: %w", err)
	}
	return &SQLiteUsageStore{db: db}, nil
}

func (s *SQLiteUsageStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *SQLiteUsageStore) Record(ctx context.Context, record usage.Record) error {
	if s == nil || s.db == nil {
		return errors.New("usage database is unavailable")
	}
	if record.ID == "" || record.Provider == "" || record.Model == "" || record.PricingStatus == "" {
		return fmt.Errorf("usage record is missing required fields")
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO model_usage (
 id, provider, model, session_id, task_id, run_id, attempt,
 input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens,
 reasoning_tokens, total_tokens, estimated_cost_usd, currency, pricing_status,
 pricing_version, input_rate_per_million, output_rate_per_million,
 cached_input_rate_per_million, cache_write_rate_per_million,
 succeeded, error_type, duration_millis, created_at_ns
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, record.ID, record.Provider, record.Model, record.SessionID, record.TaskID, record.RunID,
		record.Attempt, record.InputTokens, record.OutputTokens, record.CachedInputTokens,
		record.CacheWriteInputTokens, record.ReasoningTokens, record.TotalTokens,
		record.EstimatedCostUSD, record.Currency, record.PricingStatus, record.PricingVersion,
		record.InputRatePerMillion, record.OutputRatePerMillion, record.CachedInputRatePerMillion,
		record.CacheWriteRatePerMillion, record.Succeeded, record.ErrorType, record.DurationMillis,
		record.CreatedAt.UTC().UnixNano())
	if err != nil {
		return fmt.Errorf("insert usage record: %w", err)
	}
	return nil
}

func (s *SQLiteUsageStore) Query(ctx context.Context, filter usage.Filter) ([]usage.Record, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("usage database is unavailable")
	}
	query := `SELECT id, provider, model, session_id, task_id, run_id, attempt,
input_tokens, output_tokens, cached_input_tokens, cache_write_input_tokens,
reasoning_tokens, total_tokens, estimated_cost_usd, currency, pricing_status,
pricing_version, input_rate_per_million, output_rate_per_million,
cached_input_rate_per_million, cache_write_rate_per_million,
succeeded, error_type, duration_millis, created_at_ns FROM model_usage WHERE 1=1`
	args := make([]any, 0, 6)
	if !filter.From.IsZero() {
		query += " AND created_at_ns >= ?"
		args = append(args, filter.From.UTC().UnixNano())
	}
	if !filter.Until.IsZero() {
		query += " AND created_at_ns < ?"
		args = append(args, filter.Until.UTC().UnixNano())
	}
	if filter.Provider != "" {
		query += " AND provider = ?"
		args = append(args, filter.Provider)
	}
	if filter.Model != "" {
		query += " AND model = ?"
		args = append(args, filter.Model)
	}
	if filter.SessionID != "" {
		query += " AND session_id = ?"
		args = append(args, filter.SessionID)
	}
	if filter.TaskID != "" {
		query += " AND task_id = ?"
		args = append(args, filter.TaskID)
	}
	query += " ORDER BY created_at_ns DESC"
	// A zero limit means all matching records. Reports and exports must not
	// silently omit older usage once a fixed row cap is reached.
	if filter.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, filter.Limit)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query usage records: %w", err)
	}
	defer rows.Close()

	records := make([]usage.Record, 0)
	for rows.Next() {
		var record usage.Record
		var cost sql.NullFloat64
		var createdAtNS int64
		err := rows.Scan(
			&record.ID, &record.Provider, &record.Model, &record.SessionID, &record.TaskID,
			&record.RunID, &record.Attempt, &record.InputTokens, &record.OutputTokens,
			&record.CachedInputTokens, &record.CacheWriteInputTokens, &record.ReasoningTokens,
			&record.TotalTokens, &cost, &record.Currency, &record.PricingStatus,
			&record.PricingVersion, &record.InputRatePerMillion, &record.OutputRatePerMillion,
			&record.CachedInputRatePerMillion, &record.CacheWriteRatePerMillion,
			&record.Succeeded, &record.ErrorType, &record.DurationMillis, &createdAtNS,
		)
		if err != nil {
			return nil, fmt.Errorf("scan usage record: %w", err)
		}
		if cost.Valid {
			value := cost.Float64
			record.EstimatedCostUSD = &value
		}
		record.CreatedAt = time.Unix(0, createdAtNS).UTC()
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate usage records: %w", err)
	}
	return records, nil
}

// AsyncUsageRecorder buffers usage rows and writes them away from model
// execution goroutines. Queue saturation is reported rather than blocking a
// provider response; this intentionally prioritizes the user's coding task.
type usageQueueItem struct {
	record usage.Record
	flush  chan struct{}
}

type AsyncUsageRecorder struct {
	repository usage.Repository
	queue      chan usageQueueItem
	done       chan struct{}
	mu         sync.RWMutex
	closed     bool
}

func NewAsyncUsageRecorder(repository usage.Repository, buffer int) *AsyncUsageRecorder {
	if buffer < 1 {
		buffer = 256
	}
	recorder := &AsyncUsageRecorder{
		repository: repository,
		queue:      make(chan usageQueueItem, buffer),
		done:       make(chan struct{}),
	}
	go recorder.run()
	return recorder
}

func (r *AsyncUsageRecorder) Record(ctx context.Context, record usage.Record) error {
	if r == nil || r.repository == nil {
		return errors.New("usage recorder is unavailable")
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return errors.New("usage recorder is closed")
	}
	select {
	case r.queue <- usageQueueItem{record: record}:
		return nil
	default:
		return errors.New("usage recorder queue is full; record dropped")
	}
}

func (r *AsyncUsageRecorder) run() {
	defer close(r.done)
	for item := range r.queue {
		if item.flush != nil {
			close(item.flush)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := r.repository.Record(ctx, item.record); err != nil {
			// Avoid exposing request contents; only usage metadata enters storage.
			slog.Warn("failed to persist model usage", "provider", item.record.Provider, "model", item.record.Model, "error_type", fmt.Sprintf("%T", err))
		}
		cancel()
	}
}

// Flush waits until every usage record queued before the call has been handed
// to the repository. This is intended for reporting/export paths, never for a
// model-request path. The barrier itself respects the caller's deadline. A
// shared lock lets model-request Record calls remain non-blocking while Flush
// waits for queue capacity.
func (r *AsyncUsageRecorder) Flush(ctx context.Context) error {
	if r == nil {
		return nil
	}
	barrier := make(chan struct{})
	r.mu.RLock()
	if r.closed {
		r.mu.RUnlock()
		select {
		case <-r.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case r.queue <- usageQueueItem{flush: barrier}:
		r.mu.RUnlock()
	case <-ctx.Done():
		r.mu.RUnlock()
		return ctx.Err()
	}
	select {
	case <-barrier:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *AsyncUsageRecorder) Close(ctx context.Context) error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if !r.closed {
		r.closed = true
		close(r.queue)
	}
	r.mu.Unlock()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var _ usage.Repository = (*SQLiteUsageStore)(nil)
var _ usage.Recorder = (*AsyncUsageRecorder)(nil)
