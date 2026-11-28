package session

import (
	"context"
	"strings"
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

func TestRecommendationFirstWorkflowRequiresReviewAndFinalPlanApproval(t *testing.T) {
	base := t.TempDir()
	store, err := NewStore(base, "/workspace/plan-test")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := store.StartPlanning(sessionID, "Build reliable session recovery")
	if err != nil {
		t.Fatal(err)
	}
	if workflow.Stage != PlanningRecommendations {
		t.Fatalf("initial stage = %s, want recommendations", workflow.Stage)
	}

	workflow, err = store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Recovery architecture", Title: "Snapshot-first recovery",
		Proposal:     "Restore the latest valid snapshot and replay subsequent journal events.",
		Rationale:    "Limits recovery work while retaining the journal as the source of truth.",
		Alternatives: []string{"Replay the entire journal"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pendingRecommendation(&workflow) == nil {
		t.Fatal("proposed recommendation was not left pending")
	}
	if _, err := store.FinalizeRecommendations(sessionID); err == nil {
		t.Fatal("recommendations finalized before user review")
	}

	// A process restart must not discard or implicitly approve the pending item.
	store, err = NewStore(base, "/workspace/plan-test")
	if err != nil {
		t.Fatal(err)
	}
	restoredWorkflow, err := store.LoadPlanningWorkflow(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	pending := pendingRecommendation(restoredWorkflow)
	if pending == nil || pending.Status != RecommendationPending {
		t.Fatalf("pending recommendation was not restored: %#v", workflow)
	}

	if _, err := store.DecideRecommendation(sessionID, pending.ID, PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	workflow, err = store.FinalizeRecommendations(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if workflow.Stage != PlanningReadyForPlan {
		t.Fatalf("finalized recommendation stage = %s", workflow.Stage)
	}

	plan, err := store.CreatePlan(sessionID, Plan{
		Title: "Session recovery", Objective: "Recover interrupted sessions safely",
		Tasks: []PlanTask{{ID: "task-001", Title: "Implement snapshot reconciliation"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != PlanAwaitingApproval {
		t.Fatalf("new final plan status = %s, want awaiting approval", plan.Status)
	}
	if len(plan.Decisions) != 1 || !strings.Contains(plan.Decisions[0].Decision, "Snapshot-first recovery") {
		t.Fatalf("approved design recommendation was not carried into the plan: %#v", plan.Decisions)
	}
	if _, err := store.UpdatePlan(sessionID, func(current *Plan) error {
		current.Tasks[0].Status = TaskInProgress
		return nil
	}); err == nil {
		t.Fatal("plan awaiting approval should not accept execution updates")
	}
	if _, _, err := store.DecidePlanApproval(sessionID, PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	approvedPlan, err := store.LoadPlan(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	approvedWorkflow, err := store.LoadPlanningWorkflow(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if approvedPlan.Status != PlanActive || approvedWorkflow.Stage != PlanningExecution {
		t.Fatalf("approval did not unlock execution: plan=%s workflow=%s", approvedPlan.Status, approvedWorkflow.Stage)
	}
}

func TestRecommendationChangesRequireReplacementAndPersistFeedback(t *testing.T) {
	store, sessionID := newPlanTestStore(t)
	_, err := store.StartPlanning(sessionID, "Design durable recovery")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Persistence", Title: "Use a single JSON file", Proposal: "Persist all plan state in one JSON file.",
		Rationale: "Simple to implement.",
	})
	if err != nil {
		t.Fatal(err)
	}
	originalID := workflow.Recommendations[0].ID
	if _, err := store.DecideRecommendation(sessionID, originalID, PlanningSuggestChanges, "Separate the execution journal from the plan state."); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(sessionID); err == nil {
		t.Fatal("workflow finalized while requested changes were unresolved")
	}
	if err := store.WaitForPlanningGate(context.Background(), sessionID); err != nil {
		t.Fatalf("changes-requested recommendation should release the old approval gate so it can be revised: %v", err)
	}
	loadedWorkflow, err := store.LoadPlanningWorkflow(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	planningContext := PlanningContext(loadedWorkflow, 4096)
	for _, want := range []string{"REVISION REQUIRED", originalID, "read-only workspace inspection", "reread when freshness", "MUST be a tool call", "NOT awaiting confirmation"} {
		if !strings.Contains(planningContext, want) {
			t.Fatalf("planning context does not direct immediate revision (%q): %s", want, planningContext)
		}
	}
	if _, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Persistence", Title: "Separate durable stores", Proposal: "Keep the plan sidecar separate from the execution journal.",
		Rationale: "Avoid coupling plan edits to execution recovery.",
	}); err == nil {
		t.Fatal("replacement was accepted without replaces_id")
	}
	workflow, err = store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Persistence", Title: "Separate durable stores", Proposal: "Keep the plan sidecar separate from the execution journal.",
		Rationale: "Avoid coupling plan edits to execution recovery.", ReplacesID: originalID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if workflow.Recommendations[0].Status != RecommendationSuperseded {
		t.Fatalf("old recommendation status = %s, want superseded", workflow.Recommendations[0].Status)
	}
	if workflow.Recommendations[1].Status != RecommendationPending {
		t.Fatalf("replacement status = %s, want pending", workflow.Recommendations[1].Status)
	}
}

func TestPlanningGateWaitsForDurableRecommendationAndPlanDecisions(t *testing.T) {
	store, sessionID := newPlanTestStore(t)
	if _, err := store.StartPlanning(sessionID, "Build recovery"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Execution", Title: "Event-driven checkpoints", Proposal: "Checkpoint after durable execution events.",
		Rationale: "Avoid periodic snapshots while the model is thinking.",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	gateDone := make(chan error, 1)
	go func() { gateDone <- store.WaitForPlanningGate(ctx, sessionID) }()
	select {
	case err := <-gateDone:
		if err == nil {
			t.Fatal("planning gate returned before the pending recommendation was decided")
		}
	case <-time.After(30 * time.Millisecond):
	}
	if _, err := store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-gateDone:
		if err != nil {
			t.Fatalf("planning gate did not release after decision: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("planning gate did not release after recommendation acceptance")
	}

	if _, err := store.FinalizeRecommendations(sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(sessionID, Plan{
		Title: "Recovery", Objective: "Recover interrupted work", Tasks: []PlanTask{{ID: "task-001", Title: "Reconcile checkpoints"}},
	}); err != nil {
		t.Fatal(err)
	}
	planGateDone := make(chan error, 1)
	go func() { planGateDone <- store.WaitForPlanningGate(ctx, sessionID) }()
	select {
	case err := <-planGateDone:
		if err == nil {
			t.Fatal("planning gate returned before final-plan approval")
		}
	case <-time.After(30 * time.Millisecond):
	}
	if _, _, err := store.DecidePlanApproval(sessionID, PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-planGateDone:
		if err != nil {
			t.Fatalf("planning gate did not release after plan approval: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("planning gate did not release after final-plan approval")
	}
}

func TestFinalPlanFeedbackReturnsToPlanningWithFeedback(t *testing.T) {
	store, sessionID := newPlanTestStore(t)
	if _, err := store.StartPlanning(sessionID, "Build session restore"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Storage", Title: "Separate plan state", Proposal: "Store planning state separately.", Rationale: "Keep execution recovery independent.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(sessionID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(sessionID, Plan{Title: "Session restore", Objective: "Restore correctly", Tasks: []PlanTask{{ID: "task-001", Title: "Build recovery"}}}); err != nil {
		t.Fatal(err)
	}
	_, workflow, err = store.DecidePlanApproval(sessionID, PlanningSuggestChanges, "Add explicit recovery simulation tests and make them a prerequisite.")
	if err != nil {
		t.Fatal(err)
	}
	if workflow.Stage != PlanningReadyForPlan || !strings.Contains(PlanningContext(&workflow, 4096), "recovery simulation tests") {
		t.Fatalf("plan feedback was not retained for plan regeneration: %#v", workflow)
	}
}

func TestFinalizeRecommendationsRequiresAtLeastOneAcceptedRecommendation(t *testing.T) {
	store, sessionID := newPlanTestStore(t)
	if _, err := store.StartPlanning(sessionID, "Implement durable recovery"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Recovery", Title: "Replay everything", Proposal: "Replay the whole execution journal.", Rationale: "Simple recovery model.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningReject, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(sessionID); err == nil {
		t.Fatal("finalized a recommendation set with no approved design input")
	}
}

func TestLoadPlanningWorkflowRepairsInterruptedFinalPlanDecision(t *testing.T) {
	for _, test := range []struct {
		name         string
		action       PlanningDecisionAction
		stage        PlanningStage
		wantPlan     PlanStatus
		wantWorkflow PlanningStage
	}{
		{name: "accepted decision", action: PlanningAccept, stage: PlanningExecution, wantPlan: PlanActive, wantWorkflow: PlanningExecution},
		{name: "rejected plan", action: PlanningReject, stage: PlanningRecommendations, wantPlan: PlanRejected, wantWorkflow: PlanningRecommendations},
		{name: "changes requested", action: PlanningSuggestChanges, stage: PlanningReadyForPlan, wantPlan: PlanRejected, wantWorkflow: PlanningReadyForPlan},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, sessionID := newPlanTestStore(t)
			workflow, err := store.StartPlanning(sessionID, "Build a durable session plan")
			if err != nil {
				t.Fatal(err)
			}
			workflow, err = store.ProposeRecommendation(sessionID, PlanningRecommendation{
				Topic: "Persistence", Title: "Separate state", Proposal: "Keep state in separate durable files.",
				Rationale: "Avoid coupling state with chat history.",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := store.FinalizeRecommendations(sessionID); err != nil {
				t.Fatal(err)
			}
			plan, err := store.CreatePlan(sessionID, Plan{
				Title: "Session plan", Objective: "Recover sessions", Tasks: []PlanTask{{ID: "task-001", Title: "Implement recovery"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			// Simulate a process interruption after the workflow decision is
			// durable but before its corresponding plan status is updated.
			restoredWorkflow, err := store.LoadPlanningWorkflow(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			restoredWorkflow.Stage = test.stage
			restoredWorkflow.FinalPlanID = plan.ID
			restoredWorkflow.Decisions = append(restoredWorkflow.Decisions, PlanningDecision{Action: test.action, CreatedAt: time.Now().UTC()})
			store.mu.Lock()
			err = store.writePlanningLocked(sessionID, *restoredWorkflow)
			store.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			restored, err := store.LoadPlanningWorkflow(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			updatedPlan, err := store.LoadPlan(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if restored.Stage != test.wantWorkflow || updatedPlan.Status != test.wantPlan {
				t.Fatalf("reconciled workflow=%s plan=%s; want workflow=%s plan=%s", restored.Stage, updatedPlan.Status, test.wantWorkflow, test.wantPlan)
			}
		})
	}
}

func TestPlanningWorkflowTerminalStateReconcilesAfterPlanCompletionOrCancellation(t *testing.T) {
	for _, test := range []struct {
		name       string
		finish     func(*Store, string) error
		wantStatus PlanStatus
		wantStage  PlanningStage
	}{
		{
			name: "completion",
			finish: func(store *Store, sessionID string) error {
				_, err := store.UpdatePlan(sessionID, func(plan *Plan) error {
					plan.Tasks[0].Status = TaskCompleted
					plan.Tasks[0].Verification = "go test ./internal/session passed"
					plan.Status = PlanCompleted
					return nil
				})
				return err
			},
			wantStatus: PlanCompleted, wantStage: PlanningCompleted,
		},
		{
			name: "cancellation",
			finish: func(store *Store, sessionID string) error {
				_, err := store.SetPlanStatus(sessionID, PlanCancelled)
				return err
			},
			wantStatus: PlanCancelled, wantStage: PlanningCancelled,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, sessionID := newPlanTestStore(t)
			workflow, err := store.StartPlanning(sessionID, "Finish a plan safely")
			if err != nil {
				t.Fatal(err)
			}
			workflow, err = store.ProposeRecommendation(sessionID, PlanningRecommendation{
				Topic: "Storage", Title: "Persist durable state", Proposal: "Use atomic per-session files.", Rationale: "Supports crash recovery.",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, ""); err != nil {
				t.Fatal(err)
			}
			if _, err := store.FinalizeRecommendations(sessionID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreatePlan(sessionID, Plan{Title: "Finish", Objective: "Exercise terminal state", Tasks: []PlanTask{{ID: "task-001", Title: "Complete or cancel"}}}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.DecidePlanApproval(sessionID, PlanningAccept, ""); err != nil {
				t.Fatal(err)
			}
			if err := test.finish(store, sessionID); err != nil {
				t.Fatal(err)
			}
			restoredWorkflow, err := store.LoadPlanningWorkflow(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			restoredPlan, err := store.LoadPlan(sessionID)
			if err != nil {
				t.Fatal(err)
			}
			if restoredPlan.Status != test.wantStatus || restoredWorkflow.Stage != test.wantStage {
				t.Fatalf("terminal state not reconciled: plan=%s workflow=%s, want plan=%s workflow=%s", restoredPlan.Status, restoredWorkflow.Stage, test.wantStatus, test.wantStage)
			}
			if test.wantStage == PlanningCompleted {
				if err := store.CompletePlanningWorkflow(sessionID); err != nil {
					t.Fatalf("completion finalization should be idempotent after reconciliation: %v", err)
				}
			}
		})
	}
}

func TestPlanningContextAdvancesAfterRecordedDecisionWithoutRepeatingAcceptance(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/planning-context")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartPlanning(sessionID, "Test post-decision planning context"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Context", Title: "Persist decisions", Proposal: "Persist each decision before continuing.",
		Rationale: "A durable decision should be enough to proceed.",
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}

	contextText := PlanningContext(&workflow, 4096)
	for _, want := range []string{
		"user's latest decision is already persisted",
		"do not ask the user to repeat or confirm acceptance",
		"another material, independent design recommendation",
		"planning_finalize_recommendations",
		"plan_create",
	} {
		if !strings.Contains(contextText, want) {
			t.Fatalf("planning context missing %q:\n%s", want, contextText)
		}
	}
	if strings.Contains(contextText, "Wait for the user's decision before proposing another") {
		t.Fatalf("planning context still tells the model to wait after the decision was recorded:\n%s", contextText)
	}
}

func TestPlanningReadyForPlanContextRequiresImmediatePlanCreation(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/planning-context-ready")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.StartPlanning(sessionID, "Test final-plan context"); err != nil {
		t.Fatal(err)
	}
	workflow, err := store.ProposeRecommendation(sessionID, PlanningRecommendation{
		Topic: "Context", Title: "Reviewed design", Proposal: "Proceed using the reviewed design.",
		Rationale: "The user has accepted this design.",
	})
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.DecideRecommendation(sessionID, workflow.Recommendations[0].ID, PlanningAccept, "")
	if err != nil {
		t.Fatal(err)
	}
	workflow, err = store.FinalizeRecommendations(sessionID)
	if err != nil {
		t.Fatal(err)
	}

	contextText := PlanningContext(&workflow, 4096)
	if !strings.Contains(contextText, "Call plan_create now") || !strings.Contains(contextText, "do not wait for another user instruction") {
		t.Fatalf("ready-for-plan context does not require immediate plan creation:\n%s", contextText)
	}
}
