package observability

import (
	"sync"
	"sync/atomic"
	"time"
)

// RequestTracker exposes model-request liveness independently from completed
// traces. It is telemetry-only: it never writes or advances a durable journal.
type RequestTracker struct {
	sequence atomic.Uint64
	mu       sync.Mutex
	started  map[uint64]time.Time
}

func NewRequestTracker() *RequestTracker {
	return &RequestTracker{started: make(map[uint64]time.Time)}
}

// Start registers an in-flight model request and returns an idempotent release.
func (t *RequestTracker) Start() func() {
	if t == nil {
		return func() {}
	}
	id := t.sequence.Add(1)
	t.mu.Lock()
	t.started[id] = time.Now()
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			delete(t.started, id)
			t.mu.Unlock()
		})
	}
}

// Snapshot returns the in-flight request count and age of the oldest request.
func (t *RequestTracker) Snapshot(now time.Time) (int64, time.Duration) {
	if t == nil {
		return 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var oldest time.Time
	for _, started := range t.started {
		if oldest.IsZero() || started.Before(oldest) {
			oldest = started
		}
	}
	if oldest.IsZero() {
		return 0, 0
	}
	return int64(len(t.started)), now.Sub(oldest)
}
