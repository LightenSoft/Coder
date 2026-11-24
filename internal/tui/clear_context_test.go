package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/session"
)

func TestClearContextPreservesPlanAndPlanningWorkflow(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/clear-context")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "user", Content: "Build a durable workflow"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, session.Record{Type: "assistant", Content: "I started the implementation."}); err != nil {
		t.Fatal(err)
	}
	oldHistory, err := agentic.NewHistory(
		agentic.NewTextMessage(agentic.RoleUser, "Build a durable workflow"),
		agentic.NewTextMessage(agentic.RoleAssistant, "I started the implementation."),
	).SaveJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(id, oldHistory); err != nil {
		t.Fatal(err)
	}

	workflow, err := store.StartPlanning(id, "Build a durable workflow")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.ProposeRecommendation(id, session.PlanningRecommendation{
		Topic: "Architecture", Title: "Preserve plan identity",
		Proposal:  "Keep plans attached to the logical Coder session.",
		Rationale: "Conversation context can be reset independently.",
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.DecideRecommendation(id, workflow.Recommendations[0].ID, session.PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.FinalizeRecommendations(id)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := store.CreatePlan(id, session.Plan{
		Title: "Durable workflow", Objective: "Preserve the approved workflow across context resets",
		Tasks: []session.PlanTask{{ID: "task-001", Title: "Implement context generations", Status: session.TaskPending}},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, workflow, err = store.DecidePlanApproval(id, session.PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != session.PlanActive || workflow.Stage != session.PlanningExecution {
		t.Fatalf("test setup: plan status=%s workflow stage=%s", plan.Status, workflow.Stage)
	}
	plan, err = store.UpdatePlan(id, func(current *session.Plan) error {
		current.Tasks[0].Status = session.TaskInProgress
		current.Tasks[0].Notes = "Implementation has started; retain this progress after reset."
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	engine := &continueTestEngine{}
	m := New(Options{Workspace: "/workspace/clear-context", Sessions: store, SessionID: id, Engine: engine})
	m.planOpen = true
	oldConversationID := m.currentConversationID()
	if oldConversationID != id {
		t.Fatalf("initial conversation ID = %q, want %q", oldConversationID, id)
	}

	if cmd := m.handleCommand("/clear-context"); cmd != nil {
		t.Fatal("/clear-context should be synchronous")
	}

	if m.sessionID != id {
		t.Fatalf("logical session changed to %q, want %q", m.sessionID, id)
	}
	if m.currentConversationID() == oldConversationID {
		t.Fatal("conversation generation did not change")
	}
	if len(engine.closed) != 1 || engine.closed[0] != oldConversationID {
		t.Fatalf("closed conversation IDs = %#v, want [%q]", engine.closed, oldConversationID)
	}
	if !m.planOpen {
		t.Fatal("plan panel was closed by context reset")
	}
	if len(m.historyCache) != 0 || len(m.history()) != 0 {
		t.Fatal("old model conversation remains available after context reset")
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 0 {
		t.Fatalf("visible transcript contains %d old records after reset", len(transcript.Records))
	}
	persistedPlan, err := store.LoadPlan(id)
	if err != nil {
		t.Fatal(err)
	}
	if persistedPlan.ID != plan.ID || persistedPlan.Revision != plan.Revision || persistedPlan.Status != plan.Status || len(persistedPlan.Tasks) != len(plan.Tasks) {
		t.Fatalf("implementation plan changed after reset: got %#v, want %#v", persistedPlan, plan)
	}
	if persistedPlan.Tasks[0].Status != session.TaskInProgress || persistedPlan.Tasks[0].Notes != plan.Tasks[0].Notes || len(persistedPlan.Decisions) != len(plan.Decisions) {
		t.Fatalf("task progress or plan decisions changed after reset: got %#v, want %#v", persistedPlan.Tasks[0], plan.Tasks[0])
	}
	persistedWorkflow, err := store.LoadPlanningWorkflow(id)
	if err != nil {
		t.Fatal(err)
	}
	if persistedWorkflow.ID != workflow.ID || persistedWorkflow.Revision != workflow.Revision || persistedWorkflow.Stage != workflow.Stage || len(persistedWorkflow.Decisions) != len(workflow.Decisions) || len(persistedWorkflow.Recommendations) != len(workflow.Recommendations) {
		t.Fatalf("planning workflow changed after reset: got %#v, want %#v", persistedWorkflow, workflow)
	}

	output := ansi.Strip(strings.Join(m.log, "\n"))
	if !strings.Contains(output, "Conversation context cleared") || !strings.Contains(output, "plan") {
		t.Fatalf("reset confirmation does not explain preserved plan: %s", output)
	}
}

func TestClearContextIsRejectedWhileTurnOrApprovalIsActive(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/clear-context-guard")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	for _, state := range []struct {
		name string
		set  func(*Model)
	}{
		{name: "busy", set: func(m *Model) { m.busy = true }},
		{name: "recovering", set: func(m *Model) { m.recovering = true }},
		{name: "pending approval", set: func(m *Model) { m.pending = &approval.Request{} }},
		{name: "queued approval", set: func(m *Model) { m.approvalQueue = []approval.Request{{}} }},
	} {
		t.Run(state.name, func(t *testing.T) {
			m := New(Options{Workspace: "/workspace/clear-context-guard", Sessions: store, SessionID: id, Engine: &continueTestEngine{}})
			before := m.currentConversationID()
			state.set(m)
			m.handleCommand("/clear-context")
			after, err := store.LoadConversationID(id)
			if err != nil {
				t.Fatal(err)
			}
			if after != before {
				t.Fatalf("conversation generation changed from %q to %q while %s", before, after, state.name)
			}
			if len(m.engine.(*continueTestEngine).closed) != 0 {
				t.Fatalf("conversation journal was closed while %s was active", state.name)
			}
		})
	}
}

func TestClearContextKeepsNewGenerationWhenOldJournalCleanupFails(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/clear-context-cleanup")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	engine := &continueTestEngine{closeErr: errors.New("journal close failed")}
	m := New(Options{Workspace: "/workspace/clear-context-cleanup", Sessions: store, SessionID: id, Engine: engine})
	oldConversationID := m.currentConversationID()

	m.clearConversationContext()

	persistedConversationID, err := store.LoadConversationID(id)
	if err != nil {
		t.Fatal(err)
	}
	if persistedConversationID == oldConversationID || m.currentConversationID() != persistedConversationID {
		t.Fatalf("reset was not committed after journal cleanup failure: persisted=%q current=%q old=%q", persistedConversationID, m.currentConversationID(), oldConversationID)
	}
	if len(engine.closed) != 1 || engine.closed[0] != oldConversationID {
		t.Fatalf("close attempts = %#v, want [%q]", engine.closed, oldConversationID)
	}
	output := ansi.Strip(strings.Join(m.log, "\n"))
	if !strings.Contains(output, "old conversation journal could not be closed cleanly") {
		t.Fatalf("cleanup warning is missing: %s", output)
	}
}
