package toolbudget

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestBudgetReservesFinalCallForCompletion(t *testing.T) {
	budget := New(4)
	for index := 0; index < 3; index++ {
		if err := budget.TryStart("read_file"); err != nil {
			t.Fatalf("TryStart() for regular call %d: %v", index+1, err)
		}
	}
	if !budget.ShouldFinalize() {
		t.Fatal("budget should require finalization after maxCalls-1 regular calls")
	}
	if err := budget.TryStart("write_file"); err == nil {
		t.Fatal("regular tool call was admitted after the finalization boundary")
	}
	used, maximum := budget.Usage()
	if used != 3 || maximum != 4 {
		t.Fatalf("Usage() = %d/%d, want 3/4", used, maximum)
	}
}

func TestBudgetEnforcesLimitAcrossConcurrentToolCalls(t *testing.T) {
	const maxCalls = 12
	const attempts = 64
	budget := New(maxCalls)
	var admitted atomic.Int64
	var wg sync.WaitGroup
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := budget.TryStart("parallel_tool"); err == nil {
				admitted.Add(1)
			}
		}()
	}
	wg.Wait()
	if got, want := admitted.Load(), int64(maxCalls-1); got != want {
		t.Fatalf("admitted %d concurrent calls, want exactly %d", got, want)
	}
	used, maximum := budget.Usage()
	if used != maxCalls-1 || maximum != maxCalls {
		t.Fatalf("Usage() = %d/%d, want %d/%d", used, maximum, maxCalls-1, maxCalls)
	}
}

func TestBudgetContextIsIsolatedPerRun(t *testing.T) {
	first := New(3)
	second := New(3)
	firstCtx := WithContext(context.Background(), first)
	if got, ok := FromContext(firstCtx); !ok || got != first {
		t.Fatalf("FromContext() = %p, %t; want %p, true", got, ok, first)
	}
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("FromContext() found a budget in a context without one")
	}
	if err := first.TryStart("first"); err != nil {
		t.Fatal(err)
	}
	if second.ShouldFinalize() {
		t.Fatal("a separate run inherited the first run's tool usage")
	}
}
