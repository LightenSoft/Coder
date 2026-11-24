package storage

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/usage"
)

type blockingUsageRepository struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingUsageRepository) Record(context.Context, usage.Record) error {
	r.once.Do(func() {
		close(r.started)
		<-r.release
	})
	return nil
}
func (r *blockingUsageRepository) Query(context.Context, usage.Filter) ([]usage.Record, error) {
	return nil, nil
}

func TestAsyncUsageRecorderDropsInsteadOfBlockingProvider(t *testing.T) {
	repository := &blockingUsageRepository{started: make(chan struct{}), release: make(chan struct{})}
	recorder := NewAsyncUsageRecorder(repository, 1)
	if err := recorder.Record(context.Background(), usage.Record{ID: "first", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced}); err != nil {
		t.Fatalf("queue first record: %v", err)
	}
	select {
	case <-repository.started:
	case <-time.After(time.Second):
		t.Fatal("usage worker did not start persisting")
	}
	if err := recorder.Record(context.Background(), usage.Record{ID: "second", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced}); err != nil {
		t.Fatalf("queue second record: %v", err)
	}
	started := time.Now()
	err := recorder.Record(context.Background(), usage.Record{ID: "third", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced})
	if err == nil || !strings.Contains(err.Error(), "queue is full") {
		t.Fatalf("queue saturation error = %v, want queue full", err)
	}
	if time.Since(started) > 100*time.Millisecond {
		t.Fatal("recording waited for the blocked storage writer")
	}

	close(repository.release)
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := recorder.Close(closeCtx); err != nil {
		t.Fatalf("drain recorder: %v", err)
	}
	if err := recorder.Record(context.Background(), usage.Record{}); err == nil {
		t.Fatalf("record after close = %v, want recorder-closed error", err)
	}
}

func TestAsyncUsageRecorderFlushWaitsForPriorWrites(t *testing.T) {
	repository := &blockingUsageRepository{started: make(chan struct{}), release: make(chan struct{})}
	recorder := NewAsyncUsageRecorder(repository, 2)
	if err := recorder.Record(context.Background(), usage.Record{ID: "first", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced}); err != nil {
		t.Fatalf("queue first record: %v", err)
	}
	select {
	case <-repository.started:
	case <-time.After(time.Second):
		t.Fatal("usage worker did not start persisting")
	}
	flushed := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		flushed <- recorder.Flush(ctx)
	}()
	select {
	case err := <-flushed:
		t.Fatalf("flush returned before the pending write completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(repository.release)
	select {
	case err := <-flushed:
		if err != nil {
			t.Fatalf("flush: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("flush did not complete after pending write")
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := recorder.Close(closeCtx); err != nil {
		t.Fatalf("close recorder: %v", err)
	}
}

func TestAsyncUsageRecorderRecordRemainsNonBlockingDuringFlush(t *testing.T) {
	repository := &blockingUsageRepository{started: make(chan struct{}), release: make(chan struct{})}
	recorder := NewAsyncUsageRecorder(repository, 1)
	if err := recorder.Record(context.Background(), usage.Record{ID: "first", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced}); err != nil {
		t.Fatalf("queue first record: %v", err)
	}
	select {
	case <-repository.started:
	case <-time.After(time.Second):
		t.Fatal("usage worker did not start persisting")
	}
	if err := recorder.Record(context.Background(), usage.Record{ID: "second", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced}); err != nil {
		t.Fatalf("queue second record: %v", err)
	}
	flushDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		flushDone <- recorder.Flush(ctx)
	}()
	started := time.Now()
	err := recorder.Record(context.Background(), usage.Record{ID: "third", Provider: "openai", Model: "gpt-test", PricingStatus: usage.PricingPriced})
	if err == nil || !strings.Contains(err.Error(), "queue is full") {
		t.Fatalf("record during blocked flush = %v, want immediate queue-full error", err)
	}
	if time.Since(started) > 100*time.Millisecond {
		t.Fatal("provider record blocked behind cost-report flush")
	}
	close(repository.release)
	if err := <-flushDone; err != nil {
		t.Fatalf("flush: %v", err)
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := recorder.Close(closeCtx); err != nil {
		t.Fatalf("close recorder: %v", err)
	}
}
