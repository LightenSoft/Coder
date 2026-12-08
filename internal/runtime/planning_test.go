package runtime

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/session"
)

func seedPlanningRecommendations(t *testing.T, store *session.Store, sessionID string) session.PlanningRecommendation {
	t.Helper()
	if _, err := store.StartPlanning(sessionID, "Add a graphical planning workflow"); err != nil {
		t.Fatal(err)
	}
	recommendation, err := store.ProposeRecommendation(sessionID, session.PlanningRecommendation{
		Topic:         "architecture",
		Title:         "Keep planning in the engine",
		Proposal:      "Expose durable planning through typed EngineService methods",
		Rationale:     "The Go engine must remain authoritative for decisions and plan state",
		Alternatives:  []string{"Write plan files from the renderer"},
		Impact:        []string{"One source of truth", "Recoverable decisions"},
		AffectedAreas: []string{"engine", "desktop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return recommendation.Recommendations[len(recommendation.Recommendations)-1]
}

func seedPlanAwaitingApproval(t *testing.T, store *session.Store, sessionID string) session.Plan {
	t.Helper()
	recommendation := seedPlanningRecommendations(t, store, sessionID)
	if _, err := store.DecideRecommendation(sessionID, recommendation.ID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.FinalizeRecommendations(sessionID); err != nil {
		t.Fatal(err)
	}
	plan, err := store.CreatePlan(sessionID, session.Plan{
		Title:     "Desktop planning integration",
		Objective: "Expose durable plan state to the desktop",
		Tasks: []session.PlanTask{
			{ID: "task-001", Title: "Add the service contract"},
			{ID: "task-002", Title: "Add the sidecar dispatcher", DependsOn: []string{"task-001"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Status != session.PlanAwaitingApproval {
		t.Fatalf("created plan status = %q, want awaiting approval", plan.Status)
	}
	return plan
}

func currentPlanningRevisions(t *testing.T, store *session.Store, sessionID string) (int, int) {
	t.Helper()
	workflow, err := store.LoadPlanningWorkflow(sessionID)
	if err != nil {
		t.Fatalf("LoadPlanningWorkflow() error = %v", err)
	}
	plan, err := store.LoadPlan(sessionID)
	if err != nil {
		t.Fatalf("LoadPlan() error = %v", err)
	}
	return workflow.Revision, plan.Revision
}

func TestEngineServiceReadsDurablePlanningSnapshot(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	if _, err := service.GetPlanningSnapshot(context.Background(), engine.GetPlanningSnapshotRequest{SessionID: runtime.SessionID}); err != nil {
		t.Fatalf("empty planning snapshot: %v", err)
	}
	seedPlanningRecommendations(t, store, runtime.SessionID)

	snapshot, err := service.GetPlanningSnapshot(context.Background(), engine.GetPlanningSnapshotRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("GetPlanningSnapshot() error = %v", err)
	}
	if snapshot.SessionID != runtime.SessionID || snapshot.Workflow == nil || snapshot.Plan != nil {
		t.Fatalf("planning snapshot = %#v", snapshot)
	}
	if snapshot.Workflow.Stage != engine.PlanningStageRecommendations || snapshot.Workflow.Revision < 1 {
		t.Fatalf("workflow snapshot = %#v", snapshot.Workflow)
	}
	if len(snapshot.Workflow.Recommendations) != 1 || snapshot.Workflow.Recommendations[0].Status != engine.RecommendationPending {
		t.Fatalf("recommendations = %#v", snapshot.Workflow.Recommendations)
	}
}

func TestEngineServicePersistsRecommendationAndFinalPlanDecisions(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	recommendation := seedPlanningRecommendations(t, store, runtime.SessionID)
	workflow, err := store.LoadPlanningWorkflow(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}

	snapshot, err := service.DecideRecommendation(context.Background(), engine.DecideRecommendationRequest{
		SessionID:                runtime.SessionID,
		RecommendationID:         recommendation.ID,
		ExpectedWorkflowRevision: workflow.Revision,
		Action:                   engine.PlanningDecisionSuggestChanges,
		Feedback:                 "Keep the typed contract independent from session storage types",
	})
	if err != nil {
		t.Fatalf("request recommendation changes: %v", err)
	}
	if snapshot.Workflow == nil || snapshot.Workflow.Recommendations[0].Status != engine.RecommendationChangesRequested ||
		snapshot.Workflow.Decisions[len(snapshot.Workflow.Decisions)-1].Feedback == "" {
		t.Fatalf("changes-requested snapshot = %#v", snapshot.Workflow)
	}

	replacement, err := store.ProposeRecommendation(runtime.SessionID, session.PlanningRecommendation{
		Topic:      "architecture",
		Title:      "Use engine-owned DTOs",
		Proposal:   "Map durable store records to transport-neutral engine DTOs",
		Rationale:  "This avoids leaking store implementation types across the service boundary",
		ReplacesID: recommendation.ID,
	})
	if err != nil {
		t.Fatalf("propose replacement recommendation: %v", err)
	}
	replacementID := replacement.Recommendations[len(replacement.Recommendations)-1].ID
	snapshot, err = service.DecideRecommendation(context.Background(), engine.DecideRecommendationRequest{
		SessionID: runtime.SessionID, RecommendationID: replacementID, ExpectedWorkflowRevision: replacement.Revision, Action: engine.PlanningDecisionAccept,
	})
	if err != nil {
		t.Fatalf("accept replacement recommendation: %v", err)
	}
	if snapshot.Workflow.Recommendations[1].Status != engine.RecommendationAccepted {
		t.Fatalf("accepted recommendation = %#v", snapshot.Workflow.Recommendations[1])
	}

	if _, err := store.FinalizeRecommendations(runtime.SessionID); err != nil {
		t.Fatalf("finalize recommendations: %v", err)
	}
	plan, err := store.CreatePlan(runtime.SessionID, session.Plan{
		Title:     "Planning API",
		Objective: "Expose durable planning decisions",
		Tasks:     []session.PlanTask{{ID: "task-001", Title: "Implement service methods"}},
	})
	if err != nil {
		t.Fatalf("create plan awaiting approval: %v", err)
	}
	if plan.Status != session.PlanAwaitingApproval {
		t.Fatalf("plan status = %q, want awaiting approval", plan.Status)
	}

	workflowRevision, planRevision := currentPlanningRevisions(t, store, runtime.SessionID)
	snapshot, err = service.DecidePlanApproval(context.Background(), engine.DecidePlanApprovalRequest{
		SessionID: runtime.SessionID, ExpectedWorkflowRevision: workflowRevision, ExpectedPlanRevision: planRevision,
		Action: engine.PlanningDecisionAccept,
	})
	if err != nil {
		t.Fatalf("accept final plan: %v", err)
	}
	if snapshot.Workflow.Stage != engine.PlanningStageExecution || snapshot.Plan.Status != engine.PlanStatusActive {
		t.Fatalf("accepted final plan snapshot = %#v", snapshot)
	}
}

func TestEngineServiceAmendsPlansAndControlsPlanStatus(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	seedPlanAwaitingApproval(t, store, runtime.SessionID)
	workflowRevision, planRevision := currentPlanningRevisions(t, store, runtime.SessionID)
	if _, err := service.DecidePlanApproval(context.Background(), engine.DecidePlanApprovalRequest{
		SessionID: runtime.SessionID, ExpectedWorkflowRevision: workflowRevision, ExpectedPlanRevision: planRevision,
		Action: engine.PlanningDecisionAccept,
	}); err != nil {
		t.Fatalf("accept plan: %v", err)
	}

	newTitle := "Implement bounded planning RPCs"
	_, planRevision = currentPlanningRevisions(t, store, runtime.SessionID)
	snapshot, err := service.AmendPlan(context.Background(), engine.AmendPlanRequest{
		SessionID: runtime.SessionID, ExpectedPlanRevision: planRevision,
		Input: engine.PlanAmendmentInput{
			Reason:      "Clarify the implementation sequence",
			Summary:     "Refine the service and protocol tasks",
			UpdateTasks: []engine.PlanTaskAmendment{{TaskID: "task-001", Title: &newTitle}},
			AddTasks:    []engine.PlanTask{{Title: "Add dispatcher contract tests"}},
		},
	})
	if err != nil {
		t.Fatalf("AmendPlan() error = %v", err)
	}
	// Accepting the final plan creates revision 2; this amendment creates revision 3.
	if snapshot.Plan == nil || snapshot.Plan.Revision != 3 || len(snapshot.Plan.Amendments) != 1 ||
		snapshot.Plan.Amendments[0].Revision != 3 ||
		snapshot.Plan.Tasks[0].Title != newTitle || len(snapshot.Plan.Tasks) != 3 {
		t.Fatalf("amended plan = %#v", snapshot.Plan)
	}

	for _, status := range []engine.PlanStatus{
		engine.PlanStatusPaused,
		engine.PlanStatusActive,
		engine.PlanStatusCancelled,
	} {
		snapshot, err = service.SetPlanStatus(context.Background(), engine.SetPlanStatusRequest{
			SessionID: runtime.SessionID, ExpectedPlanRevision: snapshot.Plan.Revision, Status: status,
		})
		if err != nil {
			t.Fatalf("SetPlanStatus(%s) error = %v", status, err)
		}
		if snapshot.Plan == nil || snapshot.Plan.Status != status {
			t.Fatalf("SetPlanStatus(%s) returned %#v", status, snapshot.Plan)
		}
	}
}

func TestEngineServiceRejectsPlanMutationDuringActiveOperation(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	seedPlanAwaitingApproval(t, store, runtime.SessionID)
	workflowRevision, planRevision := currentPlanningRevisions(t, store, runtime.SessionID)
	if _, err := service.DecidePlanApproval(context.Background(), engine.DecidePlanApprovalRequest{
		SessionID: runtime.SessionID, ExpectedWorkflowRevision: workflowRevision, ExpectedPlanRevision: planRevision,
		Action: engine.PlanningDecisionAccept,
	}); err != nil {
		t.Fatalf("accept plan: %v", err)
	}
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID: runtime.SessionID, IdempotencyKey: "active-plan-mutation", Prompt: "run a long operation",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}

	_, amendErr := service.AmendPlan(context.Background(), engine.AmendPlanRequest{
		SessionID: runtime.SessionID, ExpectedPlanRevision: planRevision + 1,
		Input: engine.PlanAmendmentInput{Reason: "Change scope", Summary: "Add a task", AddTasks: []engine.PlanTask{{Title: "New task"}}},
	})
	if !engine.IsCode(amendErr, engine.CodeConflict) {
		t.Fatalf("AmendPlan() error = %v, want conflict", amendErr)
	}
	_, statusErr := service.SetPlanStatus(context.Background(), engine.SetPlanStatusRequest{
		SessionID: runtime.SessionID, ExpectedPlanRevision: planRevision + 1, Status: engine.PlanStatusPaused,
	})
	if !engine.IsCode(statusErr, engine.CodeConflict) {
		t.Fatalf("SetPlanStatus() error = %v, want conflict", statusErr)
	}

	if _, err := service.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		active, err := runtime.Operations.HasActiveOperation(context.Background(), runtime.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("operation did not stop after cancellation")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestEngineServicePlanningAPIsRejectMissingSessionsAndInvalidDecisions(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)
	missingSession := "0123456789abcdef01234567"
	_, err := service.GetPlanningSnapshot(context.Background(), engine.GetPlanningSnapshotRequest{SessionID: missingSession})
	if !engine.IsCode(err, engine.CodeNotFound) {
		t.Fatalf("missing session error = %v, want not_found", err)
	}

	_, err = service.DecideRecommendation(context.Background(), engine.DecideRecommendationRequest{
		SessionID: missingSession, RecommendationID: "rec-missing", ExpectedWorkflowRevision: 1, Action: engine.PlanningDecisionAction("maybe"),
	})
	if !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("invalid decision error = %v, want invalid_argument", err)
	}
}

func TestEngineServiceRejectsStalePlanningRevisions(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	recommendation := seedPlanningRecommendations(t, store, runtime.SessionID)
	workflow, err := store.LoadPlanningWorkflow(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DecideRecommendation(runtime.SessionID, recommendation.ID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	_, err = service.DecideRecommendation(context.Background(), engine.DecideRecommendationRequest{
		SessionID: runtime.SessionID, RecommendationID: recommendation.ID,
		ExpectedWorkflowRevision: workflow.Revision, Action: engine.PlanningDecisionReject,
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("stale recommendation decision error = %v, want conflict", err)
	}

	service, runtime, store = newEngineServiceFixture(t, false, nil)
	seedPlanAwaitingApproval(t, store, runtime.SessionID)
	workflowRevision, planRevision := currentPlanningRevisions(t, store, runtime.SessionID)
	if _, _, err := store.DecidePlanApproval(runtime.SessionID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	_, err = service.DecidePlanApproval(context.Background(), engine.DecidePlanApprovalRequest{
		SessionID: runtime.SessionID, ExpectedWorkflowRevision: workflowRevision,
		ExpectedPlanRevision: planRevision, Action: engine.PlanningDecisionReject,
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("stale final-plan decision error = %v, want conflict", err)
	}

	service, runtime, store = newEngineServiceFixture(t, false, nil)
	seedPlanAwaitingApproval(t, store, runtime.SessionID)
	if _, _, err := store.DecidePlanApproval(runtime.SessionID, session.PlanningAccept, ""); err != nil {
		t.Fatal(err)
	}
	plan, err := store.LoadPlan(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	stalePlanRevision := plan.Revision
	if _, err := store.SetPlanStatus(runtime.SessionID, session.PlanPaused); err != nil {
		t.Fatal(err)
	}
	_, err = service.AmendPlan(context.Background(), engine.AmendPlanRequest{
		SessionID: runtime.SessionID, ExpectedPlanRevision: stalePlanRevision,
		Input: engine.PlanAmendmentInput{
			Reason: "Update the scope", Summary: "Add a verification task",
			AddTasks: []engine.PlanTask{{Title: "Verify the updated plan"}},
		},
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("stale plan amendment error = %v, want conflict", err)
	}
	_, err = service.SetPlanStatus(context.Background(), engine.SetPlanStatusRequest{
		SessionID: runtime.SessionID, ExpectedPlanRevision: stalePlanRevision,
		Status: engine.PlanStatusCancelled,
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("stale plan status error = %v, want conflict", err)
	}
}

func TestEngineServiceConcurrentPlanningDecisionsUseRevisionGuards(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	recommendation := seedPlanningRecommendations(t, store, runtime.SessionID)
	workflow, err := store.LoadPlanningWorkflow(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for _, action := range []engine.PlanningDecisionAction{
		engine.PlanningDecisionAccept,
		engine.PlanningDecisionReject,
	} {
		workers.Add(1)
		go func(action engine.PlanningDecisionAction) {
			defer workers.Done()
			<-start
			_, err := service.DecideRecommendation(context.Background(), engine.DecideRecommendationRequest{
				SessionID: runtime.SessionID, RecommendationID: recommendation.ID,
				ExpectedWorkflowRevision: workflow.Revision, Action: action,
			})
			results <- err
		}(action)
	}
	close(start)
	workers.Wait()
	close(results)

	succeeded, conflicted := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case engine.IsCode(err, engine.CodeConflict):
			conflicted++
		default:
			t.Fatalf("concurrent decision error = %v, want success or conflict", err)
		}
	}
	if succeeded != 1 || conflicted != 1 {
		t.Fatalf("concurrent outcomes: succeeded=%d conflicted=%d, want one each", succeeded, conflicted)
	}
	finalWorkflow, err := store.LoadPlanningWorkflow(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(finalWorkflow.Decisions) != 1 || finalWorkflow.Revision != workflow.Revision+1 {
		t.Fatalf("concurrent decisions produced workflow revision=%d decisions=%d", finalWorkflow.Revision, len(finalWorkflow.Decisions))
	}
}

func TestEngineServiceConcurrentPlanningSnapshotReadsAndDecision(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	seedPlanAwaitingApproval(t, store, runtime.SessionID)
	workflowRevision, planRevision := currentPlanningRevisions(t, store, runtime.SessionID)

	const readers = 24
	start := make(chan struct{})
	results := make(chan error, readers+1)
	var workers sync.WaitGroup
	for range readers {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			snapshot, err := service.GetPlanningSnapshot(context.Background(), engine.GetPlanningSnapshotRequest{
				SessionID: runtime.SessionID,
			})
			if err != nil {
				results <- err
				return
			}
			if snapshot.Workflow == nil || snapshot.Plan == nil {
				results <- fmt.Errorf("concurrent planning snapshot is incomplete: %#v", snapshot)
				return
			}
			beforeDecision := snapshot.Workflow.Revision == workflowRevision &&
				snapshot.Plan.Revision == planRevision &&
				snapshot.Workflow.Stage == engine.PlanningStageAwaitingPlanApproval &&
				snapshot.Plan.Status == engine.PlanStatusAwaitingApproval
			afterDecision := snapshot.Workflow.Revision == workflowRevision+1 &&
				snapshot.Plan.Revision == planRevision+1 &&
				snapshot.Workflow.Stage == engine.PlanningStageExecution &&
				snapshot.Plan.Status == engine.PlanStatusActive
			if !beforeDecision && !afterDecision {
				results <- fmt.Errorf("concurrent planning snapshot mixed revisions or states: %#v", snapshot)
				return
			}
			results <- nil
		}()
	}

	workers.Add(1)
	go func() {
		defer workers.Done()
		<-start
		_, err := service.DecidePlanApproval(context.Background(), engine.DecidePlanApprovalRequest{
			SessionID: runtime.SessionID, ExpectedWorkflowRevision: workflowRevision,
			ExpectedPlanRevision: planRevision, Action: engine.PlanningDecisionAccept,
		})
		results <- err
	}()

	close(start)
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Errorf("concurrent planning read or decision: %v", err)
		}
	}
}
