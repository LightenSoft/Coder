package runtime

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/session"
)

func (s *engineService) GetPlanningSnapshot(
	ctx context.Context,
	request engine.GetPlanningSnapshotRequest,
) (engine.PlanningSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return s.planningSnapshot(ctx, request.SessionID)
}

func (s *engineService) DecideRecommendation(
	ctx context.Context,
	request engine.DecideRecommendationRequest,
) (engine.PlanningSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if strings.TrimSpace(request.RecommendationID) == "" {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "recommendation_id is required", false, nil)
	}
	if err := validateExpectedRevision("expected_workflow_revision", request.ExpectedWorkflowRevision); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateExpectedRevision("expected_workflow_revision", request.ExpectedWorkflowRevision); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateExpectedRevision("expected_plan_revision", request.ExpectedPlanRevision); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validatePlanningDecision(request.Action, request.Feedback); err != nil {
		return engine.PlanningSnapshot{}, err
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	_, err := s.runtime.Sessions.DecideRecommendationAtRevision(
		request.SessionID,
		request.RecommendationID,
		session.PlanningDecisionAction(request.Action),
		request.Feedback,
		request.ExpectedWorkflowRevision,
	)
	if err != nil {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("recommendation decision could not be saved", err)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return s.planningSnapshot(ctx, request.SessionID)
}

func (s *engineService) DecidePlanApproval(
	ctx context.Context,
	request engine.DecidePlanApprovalRequest,
) (engine.PlanningSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if err := validatePlanningDecision(request.Action, request.Feedback); err != nil {
		return engine.PlanningSnapshot{}, err
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, _, err := s.runtime.Sessions.DecidePlanApprovalAtRevision(
		request.SessionID,
		session.PlanningDecisionAction(request.Action),
		request.Feedback,
		request.ExpectedWorkflowRevision,
		request.ExpectedPlanRevision,
	); err != nil {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("final plan decision could not be saved", err)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return s.planningSnapshot(ctx, request.SessionID)
}

func (s *engineService) AmendPlan(
	ctx context.Context,
	request engine.AmendPlanRequest,
) (engine.PlanningSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if err := validateExpectedRevision("expected_plan_revision", request.ExpectedPlanRevision); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := s.requireNoActiveOperation(ctx, request.SessionID, "plan cannot be amended while an operation is active"); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	input := toSessionPlanAmendmentInput(request.Input)
	if _, err := s.runtime.Sessions.AmendPlanAtRevision(request.SessionID, request.ExpectedPlanRevision, input); err != nil {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("plan amendment could not be saved", err)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return s.planningSnapshot(ctx, request.SessionID)
}

func (s *engineService) SetPlanStatus(
	ctx context.Context,
	request engine.SetPlanStatusRequest,
) (engine.PlanningSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if err := validateExpectedRevision("expected_plan_revision", request.ExpectedPlanRevision); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if request.Status != engine.PlanStatusActive &&
		request.Status != engine.PlanStatusPaused &&
		request.Status != engine.PlanStatusCancelled {
		return engine.PlanningSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "plan status must be active, paused, or cancelled", false, nil)
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := s.requireNoActiveOperation(ctx, request.SessionID, "plan status cannot change while an operation is active"); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	if _, err := s.runtime.Sessions.SetPlanStatusAtRevision(request.SessionID, session.PlanStatus(request.Status), request.ExpectedPlanRevision); err != nil {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("plan status could not be changed", err)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return s.planningSnapshot(ctx, request.SessionID)
}

func (s *engineService) planningSnapshot(ctx context.Context, sessionID string) (engine.PlanningSnapshot, error) {
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}

	// LoadPlanningWorkflow performs the store's cross-file repair for interrupted
	// final-plan decisions before the plan is projected for the host.
	workflow, err := s.runtime.Sessions.LoadPlanningWorkflow(sessionID)
	if err != nil && !errors.Is(err, session.ErrPlanningNotFound) {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("planning workflow could not be loaded", err)
	}
	plan, planErr := s.runtime.Sessions.LoadPlan(sessionID)
	if planErr != nil && !errors.Is(planErr, session.ErrPlanNotFound) {
		return engine.PlanningSnapshot{}, mapPlanningStoreError("implementation plan could not be loaded", planErr)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.PlanningSnapshot{}, err
	}
	return engine.PlanningSnapshot{
		SessionID: sessionID,
		Workflow:  toEnginePlanningWorkflow(workflow),
		Plan:      toEngineImplementationPlan(plan),
	}, nil
}

func (s *engineService) requireNoActiveOperation(ctx context.Context, sessionID, message string) error {
	active, err := s.runtime.Operations.HasActiveOperation(ctx, sessionID)
	if err != nil {
		return err
	}
	if active {
		return engine.NewServiceError(engine.CodeConflict, message, false, nil)
	}
	return nil
}

func validateExpectedRevision(name string, revision int) error {
	if revision <= 0 {
		return engine.NewServiceError(engine.CodeInvalidArgument, name+" must be a positive revision", false, nil)
	}
	return nil
}

func validatePlanningDecision(action engine.PlanningDecisionAction, feedback string) error {
	switch action {
	case engine.PlanningDecisionAccept, engine.PlanningDecisionReject, engine.PlanningDecisionSuggestChanges:
	default:
		return engine.NewServiceError(engine.CodeInvalidArgument, "decision must be accept, reject, or suggest_changes", false, nil)
	}
	if action == engine.PlanningDecisionSuggestChanges && strings.TrimSpace(feedback) == "" {
		return engine.NewServiceError(engine.CodeInvalidArgument, "feedback is required when suggesting changes", false, nil)
	}
	return nil
}

func mapPlanningStoreError(message string, err error) error {
	switch {
	case errors.Is(err, session.ErrStaleRevision):
		return engine.NewServiceError(engine.CodeConflict, "planning state changed; refresh the snapshot and retry", false, nil)
	case errors.Is(err, session.ErrPlanningNotFound), errors.Is(err, session.ErrPlanNotFound), errors.Is(err, os.ErrNotExist):
		return engine.NewServiceError(engine.CodeNotFound, "planning data was not found", false, err)
	case errors.Is(err, os.ErrPermission):
		return engine.NewServiceError(engine.CodeUnavailable, message, true, err)
	}
	var pathError *os.PathError
	if errors.As(err, &pathError) {
		return engine.NewServiceError(engine.CodeUnavailable, message, true, err)
	}
	if strings.Contains(err.Error(), "invalid session id") {
		return engine.NewServiceError(engine.CodeInvalidArgument, "session identifier is invalid", false, nil)
	}
	return engine.NewServiceError(engine.CodeFailedPrecondition, err.Error(), false, nil)
}

func toEnginePlanningWorkflow(value *session.PlanningWorkflow) *engine.PlanningWorkflow {
	if value == nil {
		return nil
	}
	result := &engine.PlanningWorkflow{
		Version: value.Version, ID: value.ID, Revision: value.Revision,
		Objective: value.Objective, Stage: engine.PlanningStage(value.Stage),
		PlanFeedback: value.PlanFeedback, FinalPlanID: value.FinalPlanID,
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
	result.Recommendations = make([]engine.PlanningRecommendation, 0, len(value.Recommendations))
	for _, recommendation := range value.Recommendations {
		copy := engine.PlanningRecommendation{
			ID: recommendation.ID, Topic: recommendation.Topic, Title: recommendation.Title,
			Proposal: recommendation.Proposal, Rationale: recommendation.Rationale,
			Alternatives:  append([]string(nil), recommendation.Alternatives...),
			Impact:        append([]string(nil), recommendation.Impact...),
			AffectedAreas: append([]string(nil), recommendation.AffectedAreas...),
			ReplacesID:    recommendation.ReplacesID,
			Status:        engine.RecommendationStatus(recommendation.Status),
			Feedback:      recommendation.Feedback,
			CreatedAt:     recommendation.CreatedAt,
		}
		if recommendation.DecidedAt != nil {
			decidedAt := *recommendation.DecidedAt
			copy.DecidedAt = &decidedAt
		}
		result.Recommendations = append(result.Recommendations, copy)
	}
	result.Decisions = make([]engine.PlanningDecision, 0, len(value.Decisions))
	for _, decision := range value.Decisions {
		result.Decisions = append(result.Decisions, engine.PlanningDecision{
			RecommendationID: decision.RecommendationID,
			Action:           engine.PlanningDecisionAction(decision.Action),
			Feedback:         decision.Feedback,
			CreatedAt:        decision.CreatedAt,
		})
	}
	return result
}

func toEngineImplementationPlan(value *session.Plan) *engine.ImplementationPlan {
	if value == nil {
		return nil
	}
	result := &engine.ImplementationPlan{
		Version: value.Version, ID: value.ID, Revision: value.Revision,
		Title: value.Title, Objective: value.Objective, Status: engine.PlanStatus(value.Status),
		CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
	result.Tasks = make([]engine.PlanTask, 0, len(value.Tasks))
	for _, task := range value.Tasks {
		result.Tasks = append(result.Tasks, toEnginePlanTask(task))
	}
	result.Decisions = make([]engine.PlanDecision, 0, len(value.Decisions))
	for _, decision := range value.Decisions {
		result.Decisions = append(result.Decisions, engine.PlanDecision{
			ID: decision.ID, Decision: decision.Decision, Rationale: decision.Rationale,
			AffectedTaskIDs: append([]string(nil), decision.AffectedTaskIDs...),
			CreatedAt:       decision.CreatedAt,
		})
	}
	result.Amendments = make([]engine.PlanAmendment, 0, len(value.Amendments))
	for _, amendment := range value.Amendments {
		copy := engine.PlanAmendment{
			ID: amendment.ID, Revision: amendment.Revision, Reason: amendment.Reason,
			Summary: amendment.Summary, TitleBefore: amendment.TitleBefore, TitleAfter: amendment.TitleAfter,
			ObjectiveBefore: amendment.ObjectiveBefore, ObjectiveAfter: amendment.ObjectiveAfter,
			CreatedAt: amendment.CreatedAt,
		}
		copy.AddedTasks = make([]engine.PlanTask, 0, len(amendment.AddedTasks))
		for _, task := range amendment.AddedTasks {
			copy.AddedTasks = append(copy.AddedTasks, toEnginePlanTask(task))
		}
		copy.RemovedTasks = make([]engine.PlanTask, 0, len(amendment.RemovedTasks))
		for _, task := range amendment.RemovedTasks {
			copy.RemovedTasks = append(copy.RemovedTasks, toEnginePlanTask(task))
		}
		copy.UpdatedTasks = make([]engine.PlanTaskAmendmentRecord, 0, len(amendment.UpdatedTasks))
		for _, change := range amendment.UpdatedTasks {
			copy.UpdatedTasks = append(copy.UpdatedTasks, engine.PlanTaskAmendmentRecord{
				TaskID: change.TaskID,
				Before: toEnginePlanTask(change.Before),
				After:  toEnginePlanTask(change.After),
			})
		}
		result.Amendments = append(result.Amendments, copy)
	}
	return result
}

func toEnginePlanTask(value session.PlanTask) engine.PlanTask {
	result := engine.PlanTask{
		ID: value.ID, Title: value.Title, Description: value.Description,
		AcceptanceCriteria: append([]string(nil), value.AcceptanceCriteria...),
		DependsOn:          append([]string(nil), value.DependsOn...),
		Status:             engine.PlanTaskStatus(value.Status), Notes: value.Notes,
		Verification: value.Verification, AffectedFiles: append([]string(nil), value.AffectedFiles...),
		CreatedAt: value.CreatedAt,
	}
	if value.StartedAt != nil {
		startedAt := *value.StartedAt
		result.StartedAt = &startedAt
	}
	if value.CompletedAt != nil {
		completedAt := *value.CompletedAt
		result.CompletedAt = &completedAt
	}
	return result
}

func toSessionPlanAmendmentInput(value engine.PlanAmendmentInput) session.PlanAmendmentInput {
	result := session.PlanAmendmentInput{
		Reason: value.Reason, Summary: value.Summary,
		Title: cloneStringPointer(value.Title), Objective: cloneStringPointer(value.Objective),
		RemoveTaskIDs: append([]string(nil), value.RemoveTaskIDs...),
	}
	for _, task := range value.AddTasks {
		// The store owns task status, timestamps, notes, verification and file
		// history for newly-added work; accept only the structural task fields.
		result.AddTasks = append(result.AddTasks, session.PlanTask{
			ID: task.ID, Title: task.Title, Description: task.Description,
			AcceptanceCriteria: append([]string(nil), task.AcceptanceCriteria...),
			DependsOn:          append([]string(nil), task.DependsOn...),
		})
	}
	for _, change := range value.UpdateTasks {
		result.UpdateTasks = append(result.UpdateTasks, session.PlanTaskAmendment{
			TaskID: change.TaskID, Title: cloneStringPointer(change.Title),
			Description:        cloneStringPointer(change.Description),
			AcceptanceCriteria: cloneStringSlicePointer(change.AcceptanceCriteria),
			DependsOn:          cloneStringSlicePointer(change.DependsOn),
			CheckpointNotes:    change.CheckpointNotes,
		})
	}
	return result
}

func cloneStringPointer(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneStringSlicePointer(value *[]string) *[]string {
	if value == nil {
		return nil
	}
	copy := append([]string(nil), (*value)...)
	return &copy
}
