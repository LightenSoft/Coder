package tools

import (
	"context"
	"testing"
	"time"
)

func TestOptionalTimeoutContextDoesNotAddDeadlineByDefault(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()

	ctx, cancel, err := optionalTimeoutContext(parent, 0)
	if err != nil {
		t.Fatalf("optionalTimeoutContext() error = %v", err)
	}
	defer cancel()
	if ctx != parent {
		t.Fatal("context without an explicit timeout should preserve the parent context")
	}
	if _, ok := ctx.Deadline(); ok {
		t.Fatal("context without an explicit timeout unexpectedly has a deadline")
	}
}

func TestOptionalTimeoutContextAddsExplicitDeadline(t *testing.T) {
	ctx, cancel, err := optionalTimeoutContext(context.Background(), 60)
	if err != nil {
		t.Fatalf("optionalTimeoutContext() error = %v", err)
	}
	defer cancel()

	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("explicit timeout should add a deadline")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > time.Minute {
		t.Fatalf("explicit deadline remaining = %s, want (0, 1m]", remaining)
	}
}

func TestOptionalTimeoutContextDoesNotExtendParentDeadline(t *testing.T) {
	parent, parentCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer parentCancel()
	parentDeadline, _ := parent.Deadline()

	ctx, cancel, err := optionalTimeoutContext(parent, 60)
	if err != nil {
		t.Fatalf("optionalTimeoutContext() error = %v", err)
	}
	defer cancel()
	got, ok := ctx.Deadline()
	if !ok || !got.Equal(parentDeadline) {
		t.Fatalf("child deadline = %v (present=%t), want parent deadline %v", got, ok, parentDeadline)
	}
}

func TestOptionalTimeoutContextRejectsNegativeTimeout(t *testing.T) {
	if _, _, err := optionalTimeoutContext(context.Background(), -1); err == nil {
		t.Fatal("optionalTimeoutContext() accepted a negative timeout")
	}
}
