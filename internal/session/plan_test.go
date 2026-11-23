package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newPlanTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	store, err := NewStore(t.TempDir(), "/workspace/plan-test")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	return store, id
}

func TestPlanPersistsAcrossStoreRestartAndTracksVerifiedCompletion(t *testing.T) {
	base := t.TempDir()
	store, err := NewStore(base, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.CreatePlan(id, Plan{
		Title: "Build session recovery", Objective: "Recover interrupted coding tasks safely",
		Tasks: []PlanTask{
			{ID: "task-001", Title: "Persist checkpoints", AcceptanceCriteria: []string{"Checkpoint state is durable"}},
			{ID: "task-002", Title: "Reconcile recovery", DependsOn: []string{"task-001"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Revision != 1 || plan.Status != PlanActive || len(plan.Tasks) != 2 {
		t.Fatalf("created plan = %#v", plan)
	}

	plan, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskInProgress
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskCompleted
		plan.Tasks[0].Verification = "go test ./internal/session passed"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	store, err = NewStore(base, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != plan.Revision || restored.Tasks[0].Status != TaskCompleted || restored.Tasks[0].Verification == "" {
		t.Fatalf("restored plan did not retain durable task state: %#v", restored)
	}
}

func TestPlanRejectsMissingDependenciesAndCycles(t *testing.T) {
	store, id := newPlanTestStore(t)
	_, err := store.CreatePlan(id, Plan{
		Title: "Invalid plan", Objective: "Exercise validation",
		Tasks: []PlanTask{{ID: "task-1", Title: "One", DependsOn: []string{"missing"}}},
	})
	if err == nil || !strings.Contains(err.Error(), "unknown task") {
		t.Fatalf("missing dependency error = %v", err)
	}

	_, err = store.CreatePlan(id, Plan{
		Title: "Cyclic plan", Objective: "Exercise cycle validation",
		Tasks: []PlanTask{
			{ID: "task-1", Title: "One", DependsOn: []string{"task-2"}},
			{ID: "task-2", Title: "Two", DependsOn: []string{"task-1"}},
		},
	})
	if err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("dependency cycle error = %v", err)
	}
}

func TestPlanMutationIsAtomicAndDoesNotAdvanceRevisionOnFailure(t *testing.T) {
	store, id := newPlanTestStore(t)
	created, err := store.CreatePlan(id, Plan{Title: "Atomic plan", Objective: "Test atomic mutation", Tasks: []PlanTask{{ID: "task-1", Title: "One"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskCompleted
		return nil // validation rejects completion without evidence
	})
	if err == nil {
		t.Fatal("expected completed task without evidence to be rejected")
	}
	got, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != created.Revision || got.Tasks[0].Status != TaskPending {
		t.Fatalf("failed mutation changed persisted plan: %#v", got)
	}
}

func TestCreatePlanArchivesPreviousTerminalPlan(t *testing.T) {
	store, id := newPlanTestStore(t)
	first, err := store.CreatePlan(id, Plan{Title: "First", Objective: "First objective", Tasks: []PlanTask{{ID: "task-1", Title: "One"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskInProgress
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskCompleted
		plan.Tasks[0].Verification = "verified"
		plan.Status = PlanCompleted
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.CreatePlan(id, Plan{Title: "Second", Objective: "Second objective", Tasks: []PlanTask{{ID: "task-1", Title: "New task"}}})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID {
		t.Fatal("new plan reused previous plan ID")
	}
	archives, err := filepath.Glob(filepath.Join(store.dir, id+".plan."+first.ID+".json"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("previous plan archive missing: paths=%v err=%v", archives, err)
	}
}

func TestPlanContextIsBoundedAndContainsCurrentTask(t *testing.T) {
	plan := &Plan{
		Revision: 7, Status: PlanActive, Title: "A plan", Objective: "A durable objective",
		Tasks: []PlanTask{{ID: "task-2", Title: "Implement recovery", Status: TaskInProgress, Description: strings.Repeat("details ", 2000)}},
	}
	got := PlanContext(plan, 1200)
	if len(got) > 1300 {
		t.Fatalf("plan context length = %d, want bounded", len(got))
	}
	if !strings.Contains(got, "CURRENT TASK: task-2") || !strings.Contains(got, "call plan_get") {
		t.Fatalf("plan context omitted current task or refresh guidance: %q", got)
	}
}

func TestLoadPlanMissingAndExport(t *testing.T) {
	store, id := newPlanTestStore(t)
	if _, err := store.LoadPlan(id); !errors.Is(err, ErrPlanNotFound) {
		t.Fatalf("LoadPlan error = %v, want ErrPlanNotFound", err)
	}
	plan, err := store.CreatePlan(id, Plan{Title: "Export me", Objective: "Keep a Markdown copy", Tasks: []PlanTask{{ID: "task-1", Title: "Write tests"}}})
	if err != nil {
		t.Fatal(err)
	}
	path, err := store.ExportPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), plan.Title) || !strings.Contains(string(content), "task-1") {
		t.Fatalf("Markdown export missing plan data: %s", content)
	}
}

func TestPlanContextDoesNotOfferTasksWithUnfinishedDependencies(t *testing.T) {
	plan := &Plan{
		Revision: 2, Status: PlanActive, Title: "Dependency-aware plan", Objective: "Do work in order",
		Tasks: []PlanTask{
			{ID: "task-1", Title: "Prerequisite", Status: TaskBlocked},
			{ID: "task-2", Title: "Dependent task", Status: TaskPending, DependsOn: []string{"task-1"}},
		},
	}
	got := PlanContext(plan, 4096)
	if strings.Contains(got, "NEXT AVAILABLE WORK: task-2") {
		t.Fatalf("plan context offered a task with an unfinished dependency: %s", got)
	}
}

func TestPlanContextMarksTerminalPlanAsNonExecutable(t *testing.T) {
	for _, status := range []PlanStatus{PlanCompleted, PlanCancelled} {
		plan := &Plan{Revision: 3, Status: status, Title: "Terminal plan", Objective: "Do not continue", Tasks: []PlanTask{{ID: "task-1", Title: "Task", Status: TaskPending}}}
		got := PlanContext(plan, 4096)
		if !strings.Contains(got, "Do not execute") && !strings.Contains(got, "Do not reopen") {
			t.Fatalf("terminal plan %s lacks a non-execution instruction: %s", status, got)
		}
	}
}
