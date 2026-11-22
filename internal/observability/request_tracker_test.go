package observability

import (
	"testing"
	"time"
)

func TestRequestTrackerTracksOldestInFlightRequest(t *testing.T) {
	tracker := NewRequestTracker()
	firstRelease := tracker.Start()
	time.Sleep(20 * time.Millisecond)
	secondRelease := tracker.Start()

	count, oldest := tracker.Snapshot(time.Now())
	if count != 2 || oldest < 15*time.Millisecond {
		t.Fatalf("snapshot = (%d, %s), want two requests and oldest age >= 15ms", count, oldest)
	}

	oldestBeforeRelease := oldest
	firstRelease()
	firstRelease() // Release is deliberately idempotent.
	count, oldest = tracker.Snapshot(time.Now())
	if count != 1 || oldest >= oldestBeforeRelease {
		t.Fatalf("snapshot after first release = (%d, %s), want the younger request only (previous oldest %s)", count, oldest, oldestBeforeRelease)
	}

	secondRelease()
	count, oldest = tracker.Snapshot(time.Now())
	if count != 0 || oldest != 0 {
		t.Fatalf("snapshot after all releases = (%d, %s), want zero", count, oldest)
	}
}
