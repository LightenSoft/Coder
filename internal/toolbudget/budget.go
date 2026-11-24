// Package toolbudget tracks the tool-call budget for one Coder agent turn.
// The final configured call is reserved for coder_finish, so regular tool
// handlers may start at most maxCalls-1 executions.
package toolbudget

import (
	"context"
	"fmt"
	"sync"
)

type contextKey struct{}

// Budget is a concurrency-safe, per-agent-run tool-call budget.
type Budget struct {
	mu       sync.Mutex
	maxCalls int
	started  int
}

// New creates a budget whose final call is reserved for the explicit
// coder_finish handoff. A non-positive limit disables enforcement.
func New(maxCalls int) *Budget {
	return &Budget{maxCalls: maxCalls}
}

// WithContext attaches a budget to the context passed through the agent run.
func WithContext(ctx context.Context, budget *Budget) context.Context {
	return context.WithValue(ctx, contextKey{}, budget)
}

// FromContext returns the current run's budget, if one is attached.
func FromContext(ctx context.Context) (*Budget, bool) {
	if ctx == nil {
		return nil, false
	}
	budget, ok := ctx.Value(contextKey{}).(*Budget)
	return budget, ok && budget != nil
}

// TryStart reserves a regular tool call before the tool handler performs any
// work. It counts failed executions as well as successful ones. Calls that
// arrive after the regular-call allowance are rejected without incrementing
// the counter or invoking their handlers.
func (b *Budget) TryStart(toolName string) error {
	if b == nil || b.maxCalls <= 0 {
		return nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	allowed := b.maxCalls - 1
	if b.started >= allowed {
		return fmt.Errorf(
			"tool-call budget reached (%d of %d total calls used): %q was not executed; the remaining call is reserved for coder_finish, so stop using tools and hand off a summary",
			b.started, b.maxCalls, toolName,
		)
	}
	b.started++
	return nil
}

// ShouldFinalize reports whether all regular tool-call slots have been used.
func (b *Budget) ShouldFinalize() bool {
	if b == nil || b.maxCalls <= 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.started >= b.maxCalls-1
}

// Usage returns the number of admitted regular tool calls and the configured
// total call limit, including the reserved finalization call.
func (b *Budget) Usage() (used, maxCalls int) {
	if b == nil {
		return 0, 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.started, b.maxCalls
}
