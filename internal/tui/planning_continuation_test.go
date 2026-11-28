package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

type planningContinuationTestEngine struct {
	prompts []string
}

func (e *planningContinuationTestEngine) RunStream(_ context.Context, _ string, prompt string, _ []agentic.Message) (*agentic.StreamResult, []string, error) {
	e.prompts = append(e.prompts, prompt)
	return nil, nil, nil
}

func newPlanningContinuationModel(t *testing.T, engine *planningContinuationTestEngine) (*Model, *session.Store, string) {
	t.Helper()
	store, err := session.NewStore(t.TempDir(), "/workspace/planning-continuation")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartPlanning(id, "Implement automatic planning continuation"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProposeRecommendation(id, session.PlanningRecommendation{
		Topic: "Workflow", Title: "Resume after acceptance",
		Proposal:  "Continue the durable workflow immediately after a decision.",
		Rationale: "An accepted decision should be sufficient to move to the next planning action.",
	}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Workspace: "/workspace/planning-continuation",
		Sessions:  store,
		SessionID: id,
		Engine:    engine,
		Planning:  true,
	})
	// Keep these unit tests focused on the execution command rather than the
	// independent plan-panel clock command.
	m.planClockRunning = true
	return m, store, id
}

func TestAcceptingRecommendationStartsHiddenPlanningContinuationWhenTurnEnded(t *testing.T) {
	engine := &planningContinuationTestEngine{}
	m, store, id := newPlanningContinuationModel(t, engine)

	cmd := m.applyPlanningDecision(session.PlanningAccept, "")
	if cmd == nil {
		t.Fatal("accepting a recommendation after the previous turn ended should start an automatic continuation")
	}
	if !m.busy {
		t.Fatal("automatic planning continuation did not mark the model busy")
	}
	if _, ok := cmd().(streamReadyMsg); !ok {
		t.Fatal("planning continuation command did not invoke the chat engine")
	}
	if len(engine.prompts) != 1 || !strings.Contains(engine.prompts[0], "APPLICATION-TRIGGERED PLANNING CONTINUATION") {
		t.Fatalf("engine prompts = %#v, want one application planning continuation", engine.prompts)
	}
	if strings.Contains(engine.prompts[0], "User request:") {
		t.Fatalf("internal continuation was wrapped as a new user task: %q", engine.prompts[0])
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range transcript.Records {
		if record.Type == "user" && strings.Contains(record.Content, "APPLICATION-TRIGGERED PLANNING CONTINUATION") {
			t.Fatal("internal planning continuation leaked into the visible user transcript")
		}
	}
}

func TestDecisionDuringActiveTurnResumesOnlyWhenWorkflowDidNotAdvance(t *testing.T) {
	t.Run("resume when turn ends without next workflow action", func(t *testing.T) {
		engine := &planningContinuationTestEngine{}
		m, _, _ := newPlanningContinuationModel(t, engine)
		m.busy = true
		m.started = time.Now()

		if cmd := m.applyPlanningDecision(session.PlanningAccept, ""); cmd != nil {
			t.Fatal("decision during an active run must let the existing planning gate resume first")
		}
		if m.pendingPlanningContinuation == nil {
			t.Fatal("decision during active run was not retained for finish-turn reconciliation")
		}
		cmd := m.finishTurn()
		if cmd == nil || !m.busy {
			t.Fatal("turn completion did not start the required automatic continuation")
		}
		if _, ok := cmd().(streamReadyMsg); !ok {
			t.Fatal("automatic continuation did not invoke the chat engine")
		}
		if len(engine.prompts) != 1 {
			t.Fatalf("continuation calls = %d, want 1", len(engine.prompts))
		}
	})

	t.Run("do not duplicate next pending recommendation", func(t *testing.T) {
		engine := &planningContinuationTestEngine{}
		m, store, id := newPlanningContinuationModel(t, engine)
		m.busy = true
		m.started = time.Now()
		if cmd := m.applyPlanningDecision(session.PlanningAccept, ""); cmd != nil {
			t.Fatal("decision during an active run unexpectedly started a second run")
		}
		if _, err := store.ProposeRecommendation(id, session.PlanningRecommendation{
			Topic: "Next decision", Title: "A separate recommendation",
			Proposal:  "Review the next independent design choice.",
			Rationale: "It is materially different from the first recommendation.",
		}); err != nil {
			t.Fatal(err)
		}
		if cmd := m.finishTurn(); cmd != nil {
			// Notifications are disabled by default, so there should be no command
			// when the newly-created pending recommendation already advances state.
			msg := cmd()
			if _, startsContinuation := msg.(streamReadyMsg); startsContinuation {
				t.Fatal("TUI started another model run while a new recommendation was pending")
			}
		}
		if m.busy {
			t.Fatal("TUI should remain idle while the next recommendation awaits approval")
		}
		if len(engine.prompts) != 0 {
			t.Fatalf("continuation calls = %d, want none", len(engine.prompts))
		}
	})
}

func TestAcceptingFinalPlanAutomaticallyStartsImplementationTurn(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-approval-continuation")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := store.StartPlanning(id, "Implement approved plan")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.ProposeRecommendation(id, session.PlanningRecommendation{
		Topic: "Architecture", Title: "Use durable tasks",
		Proposal:  "Track implementation tasks in the durable plan.",
		Rationale: "This enables resumable execution.",
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.DecideRecommendation(id, workflow.Recommendations[0].ID, session.PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(id); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(id, session.Plan{
		Title: "Approved implementation", Objective: "Build the durable workflow",
		Tasks: []session.PlanTask{{ID: "task-001", Title: "Implement task tracking"}},
	}); err != nil {
		t.Fatal(err)
	}

	engine := &planningContinuationTestEngine{}
	m := New(Options{
		Workspace: "/workspace/plan-approval-continuation",
		Sessions:  store,
		SessionID: id,
		Engine:    engine,
		Planning:  true,
	})
	m.planClockRunning = true
	cmd := m.applyPlanningDecision(session.PlanningAccept, "")
	if cmd == nil || !m.busy {
		t.Fatal("accepting the final plan should automatically start implementation")
	}
	if _, ok := cmd().(streamReadyMsg); !ok {
		t.Fatal("plan-approval continuation did not invoke the chat engine")
	}
	loadedWorkflow, err := store.LoadPlanningWorkflow(id)
	if err != nil {
		t.Fatal(err)
	}
	if loadedWorkflow.Stage != session.PlanningExecution {
		t.Fatalf("workflow stage = %s, want execution", loadedWorkflow.Stage)
	}
	if len(engine.prompts) != 1 || !strings.Contains(engine.prompts[0], "begin the next eligible task") {
		t.Fatalf("implementation continuation prompts = %#v", engine.prompts)
	}
}

func TestActivePlanRunIsNotDuplicatedWhenItStartsTaskAfterApproval(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-active-continuation")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := store.StartPlanning(id, "Start the approved task")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.ProposeRecommendation(id, session.PlanningRecommendation{
		Topic: "Execution", Title: "Start from a durable task",
		Proposal:  "Start the next task only after the user approves the final plan.",
		Rationale: "Preserves the explicit final-plan approval gate.",
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.DecideRecommendation(id, workflow.Recommendations[0].ID, session.PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(id); err != nil {
		t.Fatal(err)
	}
	_, err = store.CreatePlan(id, session.Plan{
		Title: "Approved plan", Objective: "Execute task once",
		Tasks: []session.PlanTask{{ID: "task-001", Title: "Start implementation"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	engine := &planningContinuationTestEngine{}
	m := New(Options{Workspace: "/workspace/plan-active-continuation", Sessions: store, SessionID: id, Engine: engine})
	m.busy = true
	m.started = time.Now()
	if cmd := m.applyPlanningDecision(session.PlanningAccept, ""); cmd != nil {
		t.Fatal("approval during an active run should not start a parallel run")
	}
	if _, err := store.UpdatePlan(id, func(current *session.Plan) error {
		current.Tasks[0].Status = session.TaskInProgress
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if cmd := m.finishTurn(); cmd != nil {
		if _, startsContinuation := cmd().(streamReadyMsg); startsContinuation {
			t.Fatal("TUI started a duplicate execution run after the active run had started a task")
		}
	}
	if m.busy || len(engine.prompts) != 0 || !planHasInProgressTask(m.plan) {
		t.Fatalf("unexpected post-turn state: busy=%t prompts=%d activeTask=%t", m.busy, len(engine.prompts), planHasInProgressTask(m.plan))
	}
}
