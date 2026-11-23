package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ubpat16/coder/internal/session"
)

func TestPlanCommandDisplaysPausesResumesAndExportsPlan(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-ui")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreatePlan(id, session.Plan{
		Title: "Implement durable plans", Objective: "Retain implementation state across context compaction",
		Tasks: []session.PlanTask{
			{ID: "task-001", Title: "Persist plans", Status: session.TaskPending},
			{ID: "task-002", Title: "Inject plan context", Status: session.TaskPending},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{Sessions: store, SessionID: id})

	m.handleCommand("/plan")
	joined := strings.Join(m.log, "\n")
	if !strings.Contains(joined, "Implement durable plans") || !strings.Contains(joined, "task-001") {
		t.Fatalf("/plan output did not contain plan and tasks: %s", joined)
	}

	m.handleCommand("/plan pause")
	plan, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != session.PlanPaused {
		t.Fatalf("plan status after pause = %s", plan.Status)
	}
	m.handleCommand("/plan resume")
	plan, err = store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != session.PlanActive {
		t.Fatalf("plan status after resume = %s", plan.Status)
	}

	m.handleCommand("/plan export")
	entries, err := filepath.Glob(filepath.Join(filepath.Dir(store.HarnessDirectory()), id+".plan.md"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("export file not found: paths=%v err=%v", entries, err)
	}
	if _, err := os.Stat(entries[0]); err != nil {
		t.Fatal(err)
	}
}

func TestPlanAutoCommandRetainsAutomaticPlanningToggle(t *testing.T) {
	m := New(Options{Planning: true})
	m.handleCommand("/plan auto off")
	if m.planning {
		t.Fatal("/plan auto off did not disable automatic planning")
	}
	m.handleCommand("/plan auto on")
	if !m.planning {
		t.Fatal("/plan auto on did not enable automatic planning")
	}
}

func TestPlanCancelRetiresPlan(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-cancel")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreatePlan(id, session.Plan{Title: "Cancel me", Objective: "Exercise cancellation", Tasks: []session.PlanTask{{ID: "task-1", Title: "One"}}})
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{Sessions: store, SessionID: id})
	m.handleCommand("/plan cancel")
	plan, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != session.PlanCancelled {
		t.Fatalf("plan status after cancel = %s, want cancelled", plan.Status)
	}
}
