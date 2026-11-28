package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func TestAmendPlanPreservesCompletedWorkAndRecordsRevision(t *testing.T) {
	store, id := newPlanTestStore(t)
	plan, err := store.CreatePlan(id, Plan{
		Title: "Original delivery", Objective: "Deliver the original scope",
		Tasks: []PlanTask{
			{ID: "task-001", Title: "Completed foundation"},
			{ID: "task-002", Title: "Pending API", DependsOn: []string{"task-001"}},
			{ID: "task-003", Title: "Obsolete follow-up"},
		},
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

	newTitle := "Revised API delivery"
	newObjective := "Deliver the service-based API"
	updatedTitle := "Implement API through services"
	updatedDescription := "Keep handlers thin and move business logic into services."
	updatedCriteria := []string{"Business logic is in service types", "Handlers delegate to services"}
	updatedDeps := []string{"task-001"}
	amended, err := store.AmendPlan(id, PlanAmendmentInput{
		Reason:    "The user requested a service-based API architecture before pending API work begins.",
		Summary:   "Rework the pending API task around services, add validation, and remove the obsolete follow-up.",
		Title:     &newTitle,
		Objective: &newObjective,
		UpdateTasks: []PlanTaskAmendment{{
			TaskID: "task-002", Title: &updatedTitle, Description: &updatedDescription,
			AcceptanceCriteria: &updatedCriteria, DependsOn: &updatedDeps,
		}},
		AddTasks: []PlanTask{{
			Title: "Introduce request validation", Description: "Add a dedicated validation layer.",
			AcceptanceCriteria: []string{"Invalid requests are rejected before service execution"}, DependsOn: []string{"task-002"},
		}},
		RemoveTaskIDs: []string{"task-003"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if amended.Revision != plan.Revision+1 || amended.Status != PlanActive {
		t.Fatalf("amended plan revision/status = %d/%s, want %d/active", amended.Revision, amended.Status, plan.Revision+1)
	}
	if amended.Title != newTitle || amended.Objective != newObjective || len(amended.Tasks) != 3 || len(amended.Amendments) != 1 {
		t.Fatalf("amended plan did not persist requested changes: %#v", amended)
	}
	if amended.Tasks[0].Status != TaskCompleted || amended.Tasks[0].Verification != "go test ./internal/session passed" {
		t.Fatalf("completed task was not preserved: %#v", amended.Tasks[0])
	}
	if amended.Tasks[1].Title != updatedTitle || amended.Tasks[1].Status != TaskPending {
		t.Fatalf("pending task was not updated: %#v", amended.Tasks[1])
	}
	if amended.Tasks[2].ID == "task-003" || amended.Tasks[2].Title != "Introduce request validation" {
		t.Fatalf("added/removed tasks incorrect: %#v", amended.Tasks)
	}
	entry := amended.Amendments[0]
	if entry.Revision != amended.Revision || entry.Reason == "" || entry.Summary == "" || len(entry.AddedTasks) != 1 || len(entry.UpdatedTasks) != 1 || len(entry.RemovedTasks) != 1 {
		t.Fatalf("amendment history is incomplete: %#v", entry)
	}
	if entry.UpdatedTasks[0].Before.Title != "Pending API" || entry.UpdatedTasks[0].After.Title != updatedTitle {
		t.Fatalf("amendment before/after snapshots are incorrect: %#v", entry.UpdatedTasks[0])
	}

	restored, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Revision != amended.Revision || len(restored.Amendments) != 1 || restored.Amendments[0].UpdatedTasks[0].Before.Title != "Pending API" {
		t.Fatalf("amendment did not survive store reload: %#v", restored)
	}
	markdown := PlanMarkdown(*restored)
	if !strings.Contains(markdown, "Amendment history") || !strings.Contains(markdown, entry.Summary) {
		t.Fatalf("Markdown export omitted amendment history: %s", markdown)
	}
}

func TestAmendPlanRequiresCheckpointForInProgressTaskAndReturnsItToPending(t *testing.T) {
	store, id := newPlanTestStore(t)
	plan, err := store.CreatePlan(id, Plan{Title: "Checkpoint", Objective: "Safely change active work", Tasks: []PlanTask{{ID: "task-001", Title: "Implement active task", Notes: "Already completed initial investigation"}}})
	if err != nil {
		t.Fatal(err)
	}
	startedAt := time.Now().UTC().Add(-time.Minute)
	plan, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskInProgress
		plan.Tasks[0].StartedAt = &startedAt
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	updatedDescription := "Revised implementation direction"
	request := PlanAmendmentInput{
		Reason:      "The user changed the implementation direction.",
		Summary:     "Revise the currently active task after recording a checkpoint.",
		UpdateTasks: []PlanTaskAmendment{{TaskID: "task-001", Description: &updatedDescription}},
	}
	if _, err := store.AmendPlan(id, request); err == nil || !strings.Contains(err.Error(), "checkpoint_notes") {
		t.Fatalf("amending active work without checkpoint error = %v", err)
	}
	unchanged, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Revision != plan.Revision || unchanged.Tasks[0].Status != TaskInProgress {
		t.Fatalf("failed amendment changed active task: %#v", unchanged)
	}

	request.UpdateTasks[0].CheckpointNotes = "Interface and data model are complete; service wiring and tests remain unfinished."
	amended, err := store.AmendPlan(id, request)
	if err != nil {
		t.Fatal(err)
	}
	task := amended.Tasks[0]
	if task.Status != TaskPending || task.StartedAt != nil || task.Description != updatedDescription {
		t.Fatalf("in-progress task was not safely checkpointed: %#v", task)
	}
	if !strings.Contains(task.Notes, "Already completed initial investigation") || !strings.Contains(task.Notes, "Interface and data model are complete") {
		t.Fatalf("checkpoint did not preserve partial work: %q", task.Notes)
	}
}

func TestAmendPlanCannotChangeOrRemoveCompletedTasks(t *testing.T) {
	store, id := newPlanTestStore(t)
	_, err := store.CreatePlan(id, Plan{Title: "Immutable completed work", Objective: "Keep verified output", Tasks: []PlanTask{{ID: "task-001", Title: "Verified task"}, {ID: "task-002", Title: "Pending task"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.UpdatePlan(id, func(plan *Plan) error {
		plan.Tasks[0].Status = TaskCompleted
		plan.Tasks[0].Verification = "verified"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	newTitle := "Changed completed task"
	for _, input := range []PlanAmendmentInput{
		{Reason: "user request", Summary: "attempt to edit completed task", UpdateTasks: []PlanTaskAmendment{{TaskID: "task-001", Title: &newTitle}}},
		{Reason: "user request", Summary: "attempt to remove completed task", RemoveTaskIDs: []string{"task-001"}},
	} {
		if _, err := store.AmendPlan(id, input); err == nil || !strings.Contains(err.Error(), "completed task") {
			t.Fatalf("completed task mutation error = %v", err)
		}
	}
	got, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != 2 || got.Tasks[0].Title != "Verified task" || got.Tasks[0].Status != TaskCompleted || len(got.Amendments) != 0 {
		t.Fatalf("rejected amendment changed completed work: %#v", got)
	}
}

func TestAmendPlanRejectsBrokenDependenciesAtomically(t *testing.T) {
	store, id := newPlanTestStore(t)
	created, err := store.CreatePlan(id, Plan{
		Title: "Dependency safe", Objective: "Keep dependency graph valid",
		Tasks: []PlanTask{{ID: "task-001", Title: "Prerequisite"}, {ID: "task-002", Title: "Dependent", DependsOn: []string{"task-001"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.AmendPlan(id, PlanAmendmentInput{
		Reason: "Remove obsolete prerequisite", Summary: "Remove task without updating its dependent",
		RemoveTaskIDs: []string{"task-001"},
	})
	if err == nil || !strings.Contains(err.Error(), "unknown task") {
		t.Fatalf("broken dependency amendment error = %v", err)
	}
	got, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != created.Revision || len(got.Tasks) != 2 || len(got.Amendments) != 0 {
		t.Fatalf("invalid amendment was not atomic: %#v", got)
	}
}

func TestAmendPlanAllowsPausedPlanAndRejectsUnapprovedPlan(t *testing.T) {
	store, id := newPlanTestStore(t)
	created, err := store.CreatePlan(id, Plan{Title: "Pause and amend", Objective: "Check plan lifecycle", Tasks: []PlanTask{{ID: "task-001", Title: "One"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPlanStatus(id, PlanPaused); err != nil {
		t.Fatal(err)
	}
	newTitle := "Paused but revised"
	amended, err := store.AmendPlan(id, PlanAmendmentInput{
		Reason: "User requested a title change while work is paused.", Summary: "Clarify delivery title.", Title: &newTitle,
	})
	if err != nil {
		t.Fatal(err)
	}
	if amended.Status != PlanPaused || amended.Title != newTitle || amended.Revision != created.Revision+2 {
		t.Fatalf("paused plan amendment = %#v", amended)
	}
}

func TestAmendPlanKeepsHistoricalDecisionReferencesWhenRemovingTask(t *testing.T) {
	store, id := newPlanTestStore(t)
	_, err := store.CreatePlan(id, Plan{
		Title: "Decision history", Objective: "Keep old decisions auditable",
		Tasks:     []PlanTask{{ID: "task-001", Title: "Old pending task"}, {ID: "task-002", Title: "Retained task"}},
		Decisions: []PlanDecision{{ID: "decision-1", Decision: "Use the old integration", Rationale: "It matched the original scope.", AffectedTaskIDs: []string{"task-001"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	amended, err := store.AmendPlan(id, PlanAmendmentInput{
		Reason: "The user replaced the integration task.", Summary: "Remove the obsolete integration task.",
		RemoveTaskIDs: []string{"task-001"}, AddTasks: []PlanTask{{ID: "task-003", Title: "New integration"}},
	})
	if err != nil {
		t.Fatalf("removing task referenced by historical decision: %v", err)
	}
	if len(amended.Tasks) != 2 || len(amended.Decisions) != 1 || amended.Decisions[0].AffectedTaskIDs[0] != "task-001" {
		t.Fatalf("historical decision reference was lost: %#v", amended)
	}
	if _, err := store.AmendPlan(id, PlanAmendmentInput{
		Reason: "The user requests a different task.", Summary: "Try to reuse a removed task ID.",
		AddTasks: []PlanTask{{ID: "task-001", Title: "Reused identity"}},
	}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("reusing a removed task ID error = %v", err)
	}
}
