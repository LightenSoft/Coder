package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/usage"
)

func TestSQLiteUsageStorePersistsAndFiltersRequestRecords(t *testing.T) {
	store, err := NewSQLiteUsageStore(filepath.Join(t.TempDir(), "nested", "usage.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	first := usage.Record{
		ID: "request-1", Provider: "openai", Model: "gpt-a", SessionID: "session-a", TaskID: "task-a", Attempt: 1,
		ModelUsage:       usage.ModelUsage{InputTokens: 100, OutputTokens: 50, CachedInputTokens: 20, ReasoningTokens: 10, TotalTokens: 150},
		EstimatedCostUSD: floatPointer(0.001), Currency: usage.CurrencyUSD, PricingStatus: usage.PricingPriced,
		PricingVersion: "2026-11-01", Succeeded: true,
		CreatedAt: time.Date(2026, 11, 23, 10, 0, 0, 100, time.UTC),
	}
	second := first
	second.ID, second.Model, second.TaskID = "request-2", "gpt-b", "task-b"
	second.CreatedAt = first.CreatedAt.Add(time.Nanosecond)
	second.EstimatedCostUSD = nil
	second.PricingStatus = usage.PricingUnknown
	second.Succeeded = false
	if err := store.Record(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	if err := store.Record(context.Background(), second); err != nil {
		t.Fatal(err)
	}

	all, err := store.Query(context.Background(), usage.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != second.ID || all[1].ID != first.ID {
		t.Fatalf("records not ordered by timestamp: %#v", all)
	}
	if all[0].EstimatedCostUSD != nil || all[0].PricingStatus != usage.PricingUnknown || all[0].Succeeded {
		t.Fatalf("nullable cost or status was not preserved: %#v", all[0])
	}

	filtered, err := store.Query(context.Background(), usage.Filter{
		From: first.CreatedAt, Until: second.CreatedAt,
		Provider: "openai", SessionID: "session-a", TaskID: "task-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].ID != first.ID {
		t.Fatalf("unexpected filtered records: %#v", filtered)
	}
}

func floatPointer(value float64) *float64 { return &value }
