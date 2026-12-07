package headless

import (
	"context"
	"io"
	"testing"

	"github.com/ubpat16/coder/internal/engine"
)

type planningDispatcherStub struct {
	engine.EngineService
	snapshot         engine.PlanningSnapshot
	getFn            func(context.Context, engine.GetPlanningSnapshotRequest) (engine.PlanningSnapshot, error)
	recommendationFn func(context.Context, engine.DecideRecommendationRequest) (engine.PlanningSnapshot, error)
	planDecisionFn   func(context.Context, engine.DecidePlanApprovalRequest) (engine.PlanningSnapshot, error)
	amendFn          func(context.Context, engine.AmendPlanRequest) (engine.PlanningSnapshot, error)
	statusFn         func(context.Context, engine.SetPlanStatusRequest) (engine.PlanningSnapshot, error)
}

func (s *planningDispatcherStub) GetPlanningSnapshot(ctx context.Context, request engine.GetPlanningSnapshotRequest) (engine.PlanningSnapshot, error) {
	if s.getFn != nil {
		return s.getFn(ctx, request)
	}
	return s.snapshot, nil
}

func (s *planningDispatcherStub) DecideRecommendation(ctx context.Context, request engine.DecideRecommendationRequest) (engine.PlanningSnapshot, error) {
	if s.recommendationFn != nil {
		return s.recommendationFn(ctx, request)
	}
	return s.snapshot, nil
}

func (s *planningDispatcherStub) DecidePlanApproval(ctx context.Context, request engine.DecidePlanApprovalRequest) (engine.PlanningSnapshot, error) {
	if s.planDecisionFn != nil {
		return s.planDecisionFn(ctx, request)
	}
	return s.snapshot, nil
}

func (s *planningDispatcherStub) AmendPlan(ctx context.Context, request engine.AmendPlanRequest) (engine.PlanningSnapshot, error) {
	if s.amendFn != nil {
		return s.amendFn(ctx, request)
	}
	return s.snapshot, nil
}

func (s *planningDispatcherStub) SetPlanStatus(ctx context.Context, request engine.SetPlanStatusRequest) (engine.PlanningSnapshot, error) {
	if s.statusFn != nil {
		return s.statusFn(ctx, request)
	}
	return s.snapshot, nil
}

func TestControlDispatcherDispatchesTypedPlanningRPCs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sessionID := "0123456789abcdef01234567"
	snapshot := engine.PlanningSnapshot{
		SessionID: sessionID,
		Workflow: &engine.PlanningWorkflow{
			ID: "planning-test", Revision: 4, Stage: engine.PlanningStageExecution,
			Recommendations: []engine.PlanningRecommendation{{ID: "rec-1", Status: engine.RecommendationAccepted}},
		},
		Plan: &engine.ImplementationPlan{
			ID: "plan-test", Revision: 3, Status: engine.PlanStatusPaused,
			Tasks: []engine.PlanTask{{ID: "task-1", Title: "Add dispatcher"}},
		},
	}
	var gotRecommendation engine.DecideRecommendationRequest
	var gotPlanDecision engine.DecidePlanApprovalRequest
	var gotAmendment engine.AmendPlanRequest
	var gotStatus engine.SetPlanStatusRequest
	stub := &planningDispatcherStub{
		snapshot: snapshot,
		getFn: func(_ context.Context, request engine.GetPlanningSnapshotRequest) (engine.PlanningSnapshot, error) {
			if request.SessionID != sessionID {
				t.Fatalf("planning.get session_id = %q", request.SessionID)
			}
			return snapshot, nil
		},
		recommendationFn: func(_ context.Context, request engine.DecideRecommendationRequest) (engine.PlanningSnapshot, error) {
			gotRecommendation = request
			return snapshot, nil
		},
		planDecisionFn: func(_ context.Context, request engine.DecidePlanApprovalRequest) (engine.PlanningSnapshot, error) {
			gotPlanDecision = request
			return snapshot, nil
		},
		amendFn: func(_ context.Context, request engine.AmendPlanRequest) (engine.PlanningSnapshot, error) {
			gotAmendment = request
			return snapshot, nil
		},
		statusFn: func(_ context.Context, request engine.SetPlanStatusRequest) (engine.PlanningSnapshot, error) {
			gotStatus = request
			return snapshot, nil
		},
	}
	dispatcher := newControlDispatcher(ctx, cancel, stub, &controlProtocolWriter{output: io.Discard})

	cases := []struct {
		method string
		params string
	}{
		{"planning.get", `{"session_id":"` + sessionID + `"}`},
		{"planning.recommendation.decide", `{"session_id":"` + sessionID + `","recommendation_id":"rec-1","expected_workflow_revision":4,"action":"suggest_changes","feedback":"Clarify the ownership boundary"}`},
		{"planning.plan.decide", `{"session_id":"` + sessionID + `","expected_workflow_revision":4,"expected_plan_revision":3,"action":"accept"}`},
		{"planning.plan.amend", `{"session_id":"` + sessionID + `","expected_plan_revision":3,"amendment":{"reason":"scope update","summary":"add missing tests","add_tasks":[{"title":"Add tests"}]}}`},
		{"planning.plan.status.set", `{"session_id":"` + sessionID + `","expected_plan_revision":3,"status":"paused"}`},
	}
	for _, testCase := range cases {
		result, failure := dispatcher.dispatch(dispatcherRequest(testCase.method, testCase.params))
		if failure != nil {
			t.Fatalf("%s failure: %#v", testCase.method, failure)
		}
		value, ok := result.value.(engine.PlanningSnapshot)
		if !ok {
			t.Fatalf("%s response type = %T, want engine.PlanningSnapshot", testCase.method, result.value)
		}
		if value.SessionID != sessionID || value.Workflow == nil || value.Plan == nil {
			t.Fatalf("%s planning snapshot = %#v", testCase.method, value)
		}
	}

	if gotRecommendation.SessionID != sessionID || gotRecommendation.RecommendationID != "rec-1" ||
		gotRecommendation.Action != engine.PlanningDecisionSuggestChanges ||
		gotRecommendation.ExpectedWorkflowRevision != 4 ||
		gotRecommendation.Feedback != "Clarify the ownership boundary" {
		t.Fatalf("recommendation request = %#v", gotRecommendation)
	}
	if gotPlanDecision.SessionID != sessionID || gotPlanDecision.Action != engine.PlanningDecisionAccept ||
		gotPlanDecision.ExpectedWorkflowRevision != 4 || gotPlanDecision.ExpectedPlanRevision != 3 {
		t.Fatalf("plan decision request = %#v", gotPlanDecision)
	}
	if gotAmendment.SessionID != sessionID || gotAmendment.ExpectedPlanRevision != 3 || gotAmendment.Input.Reason != "scope update" ||
		gotAmendment.Input.Summary != "add missing tests" || len(gotAmendment.Input.AddTasks) != 1 ||
		gotAmendment.Input.AddTasks[0].Title != "Add tests" {
		t.Fatalf("amendment request = %#v", gotAmendment)
	}
	if gotStatus.SessionID != sessionID || gotStatus.ExpectedPlanRevision != 3 || gotStatus.Status != engine.PlanStatusPaused {
		t.Fatalf("plan status request = %#v", gotStatus)
	}
}

func TestControlDispatcherRejectsUnknownPlanningFields(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dispatcher := newControlDispatcher(ctx, cancel, &planningDispatcherStub{}, &controlProtocolWriter{output: io.Discard})

	for _, testCase := range []struct{ method, params string }{
		{"planning.get", `{"session_id":"0123456789abcdef01234567","extra":true}`},
		{"planning.plan.amend", `{"session_id":"0123456789abcdef01234567","amendment":{"reason":"r","summary":"s"},"extra":true}`},
	} {
		_, failure := dispatcher.dispatch(dispatcherRequest(testCase.method, testCase.params))
		if failure == nil || failure.code != "invalid_argument" {
			t.Fatalf("%s malformed-parameter failure = %#v, want invalid_argument", testCase.method, failure)
		}
	}
}
