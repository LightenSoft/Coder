package session

import (
	"testing"
	"time"
)

func TestPlanEventSubscriptionReceivesCommittedRevisions(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := store.SubscribePlanEvents()
	defer unsubscribe()

	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.CreatePlan(sessionID, Plan{
		Title: "Example plan", Objective: "Exercise plan events",
		Tasks: []PlanTask{{ID: "task-001", Title: "First task"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case event := <-events:
		if event.SessionID != sessionID || event.Revision != plan.Revision || event.Status != PlanActive {
			t.Fatalf("unexpected plan event: %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for plan-created event")
	}

	updated, err := store.UpdatePlan(sessionID, func(current *Plan) error {
		current.Tasks[0].Notes = "progress recorded"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		if event.Revision != updated.Revision {
			t.Fatalf("event revision = %d, want %d", event.Revision, updated.Revision)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for plan-updated event")
	}
}

func TestPlanEventSubscriptionCoalescesSlowConsumers(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := store.SubscribePlanEvents()
	defer unsubscribe()

	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.CreatePlan(sessionID, Plan{Title: "Example", Objective: "Coalesce events", Tasks: []PlanTask{{ID: "task-001", Title: "First task"}}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		plan, err = store.UpdatePlan(sessionID, func(current *Plan) error {
			current.Objective = "revision update"
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	select {
	case event := <-events:
		if event.Revision != plan.Revision {
			t.Fatalf("coalesced revision = %d, want latest revision %d", event.Revision, plan.Revision)
		}
	default:
		t.Fatal("expected coalesced plan event")
	}
}
