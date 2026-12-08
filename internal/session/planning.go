package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const planningVersion = 1

var ErrPlanningNotFound = errors.New("planning workflow not found")

type PlanningStage string

const (
	PlanningRecommendations      PlanningStage = "recommendations"
	PlanningReadyForPlan         PlanningStage = "ready_for_plan"
	PlanningAwaitingPlanApproval PlanningStage = "awaiting_plan_approval"
	PlanningExecution            PlanningStage = "execution"
	PlanningCompleted            PlanningStage = "completed"
	PlanningCancelled            PlanningStage = "cancelled"
)

type RecommendationStatus string

const (
	RecommendationPending          RecommendationStatus = "pending"
	RecommendationAccepted         RecommendationStatus = "accepted"
	RecommendationRejected         RecommendationStatus = "rejected"
	RecommendationChangesRequested RecommendationStatus = "changes_requested"
	RecommendationSuperseded       RecommendationStatus = "superseded"
)

type PlanningDecisionAction string

const (
	PlanningAccept         PlanningDecisionAction = "accept"
	PlanningReject         PlanningDecisionAction = "reject"
	PlanningSuggestChanges PlanningDecisionAction = "suggest_changes"
)

type PlanningRecommendation struct {
	ID            string               `json:"id"`
	Topic         string               `json:"topic"`
	Title         string               `json:"title"`
	Proposal      string               `json:"proposal"`
	Rationale     string               `json:"rationale"`
	Alternatives  []string             `json:"alternatives,omitempty"`
	Impact        []string             `json:"impact,omitempty"`
	AffectedAreas []string             `json:"affected_areas,omitempty"`
	ReplacesID    string               `json:"replaces_id,omitempty"`
	Status        RecommendationStatus `json:"status"`
	Feedback      string               `json:"feedback,omitempty"`
	CreatedAt     time.Time            `json:"created_at"`
	DecidedAt     *time.Time           `json:"decided_at,omitempty"`
}

type PlanningDecision struct {
	RecommendationID string                 `json:"recommendation_id,omitempty"`
	Action           PlanningDecisionAction `json:"action"`
	Feedback         string                 `json:"feedback,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
}

type PlanningWorkflow struct {
	Version         int                      `json:"version"`
	ID              string                   `json:"id"`
	Revision        int                      `json:"revision"`
	Objective       string                   `json:"objective"`
	Stage           PlanningStage            `json:"stage"`
	Recommendations []PlanningRecommendation `json:"recommendations,omitempty"`
	Decisions       []PlanningDecision       `json:"decisions,omitempty"`
	PlanFeedback    string                   `json:"plan_feedback,omitempty"`
	FinalPlanID     string                   `json:"final_plan_id,omitempty"`
	CreatedAt       time.Time                `json:"created_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

// StartPlanning creates or returns the durable recommendation workflow for a
// session. Repeated calls are idempotent so context compaction cannot create
// duplicate planning workflows.
func (s *Store) StartPlanning(sessionID, objective string) (PlanningWorkflow, error) {
	if !validID(sessionID) {
		return PlanningWorkflow{}, fmt.Errorf("invalid session id")
	}
	objective = strings.TrimSpace(objective)
	if objective == "" {
		return PlanningWorkflow{}, fmt.Errorf("planning objective is required")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if plan, err := s.loadPlanLocked(sessionID); err == nil && plan.Status != PlanCompleted && plan.Status != PlanCancelled && plan.Status != PlanRejected {
		return PlanningWorkflow{}, fmt.Errorf("session already has a non-terminal implementation plan (%s)", plan.Status)
	} else if err != nil && !errors.Is(err, ErrPlanNotFound) {
		return PlanningWorkflow{}, err
	}

	current, err := s.loadPlanningLocked(sessionID)
	if err == nil && current.Stage != PlanningCompleted && current.Stage != PlanningCancelled {
		return clonePlanningWorkflow(*current)
	}
	if err != nil && !errors.Is(err, ErrPlanningNotFound) {
		return PlanningWorkflow{}, err
	}

	id, err := newID()
	if err != nil {
		return PlanningWorkflow{}, err
	}
	now := time.Now().UTC()
	workflow := PlanningWorkflow{
		Version: planningVersion, ID: "planning-" + id, Revision: 1,
		Objective: objective, Stage: PlanningRecommendations,
		CreatedAt: now, UpdatedAt: now,
	}
	if current != nil {
		previous, readErr := os.ReadFile(s.planningPath(sessionID))
		if readErr != nil {
			return PlanningWorkflow{}, fmt.Errorf("read previous planning workflow for archival: %w", readErr)
		}
		archivePath := filepath.Join(s.dir, sessionID+".planning."+current.ID+".json")
		if err := atomicWrite(archivePath, previous, 0o600); err != nil {
			return PlanningWorkflow{}, fmt.Errorf("archive previous planning workflow: %w", err)
		}
	}
	if err := s.writePlanningLocked(sessionID, workflow); err != nil {
		return PlanningWorkflow{}, err
	}
	s.publishPlanningEvent(sessionID, workflow)
	return clonePlanningWorkflow(workflow)
}

func (s *Store) LoadPlanningWorkflow(sessionID string) (*PlanningWorkflow, error) {
	if !validID(sessionID) {
		return nil, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadPlanningWorkflowLocked(sessionID)
}

// LoadPlanningSnapshot returns a mutually consistent workflow and plan snapshot.
// Workflow reconciliation and both reads execute under one store lock.
func (s *Store) LoadPlanningSnapshot(sessionID string) (*PlanningWorkflow, *Plan, error) {
	if !validID(sessionID) {
		return nil, nil, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	workflow, workflowErr := s.loadPlanningWorkflowLocked(sessionID)
	if workflowErr != nil && !errors.Is(workflowErr, ErrPlanningNotFound) {
		return nil, nil, workflowErr
	}
	plan, planErr := s.loadPlanLocked(sessionID)
	if planErr != nil && !errors.Is(planErr, ErrPlanNotFound) {
		return nil, nil, planErr
	}
	var planCopy *Plan
	if plan != nil {
		copy, err := clonePlan(*plan)
		if err != nil {
			return nil, nil, err
		}
		planCopy = &copy
	}
	return workflow, planCopy, nil
}

func (s *Store) loadPlanningWorkflowLocked(sessionID string) (*PlanningWorkflow, error) {
	workflow, err := s.loadPlanningLocked(sessionID)
	if err != nil {
		return nil, err
	}
	// Reconcile the small cross-file commit windows between the workflow and
	// final plan. The workflow is the durable record of the user's decision.
	plan, planErr := s.loadPlanLocked(sessionID)
	if planErr != nil && !errors.Is(planErr, ErrPlanNotFound) {
		return nil, planErr
	}
	if plan != nil {
		changedWorkflow, changedPlan := false, false
		switch {
		case workflow.Stage == PlanningReadyForPlan && plan.Status == PlanAwaitingApproval && workflow.FinalPlanID == plan.ID && lastPlanDecision(workflow) == PlanningSuggestChanges:
			// The request-for-changes decision was committed before the plan's
			// rejected status. Keep the workflow ready to regenerate the plan.
			plan.Status = PlanRejected
			plan.Revision++
			plan.UpdatedAt = time.Now().UTC()
			changedPlan = true
		case workflow.Stage == PlanningReadyForPlan && plan.Status == PlanAwaitingApproval:
			// plan_create committed the draft just before the workflow stage.
			workflow.Stage = PlanningAwaitingPlanApproval
			workflow.FinalPlanID = plan.ID
			changedWorkflow = true
		case workflow.Stage == PlanningRecommendations && plan.Status == PlanAwaitingApproval && workflow.FinalPlanID == plan.ID && lastPlanDecision(workflow) == PlanningReject:
			// The rejected-plan decision was committed before the plan status.
			plan.Status = PlanRejected
			plan.Revision++
			plan.UpdatedAt = time.Now().UTC()
			changedPlan = true
		case workflow.Stage == PlanningExecution && plan.Status == PlanAwaitingApproval:
			// The accepted decision was committed; finish applying it to the plan.
			plan.Status = PlanActive
			plan.Revision++
			plan.UpdatedAt = time.Now().UTC()
			changedPlan = true
		case workflow.Stage == PlanningExecution && plan.Status == PlanCompleted:
			// The final task completion was committed before the workflow status.
			workflow.Stage = PlanningCompleted
			changedWorkflow = true
		case workflow.Stage == PlanningExecution && plan.Status == PlanCancelled:
			// The user cancelled the plan before the workflow status was updated.
			workflow.Stage = PlanningCancelled
			changedWorkflow = true
		case (workflow.Stage == PlanningReadyForPlan || workflow.Stage == PlanningRecommendations) && plan.Status == PlanAwaitingApproval:
			// A rejected/amendment-requested plan decision was committed first.
			plan.Status = PlanRejected
			plan.Revision++
			plan.UpdatedAt = time.Now().UTC()
			changedPlan = true
		case workflow.Stage == PlanningAwaitingPlanApproval && plan.Status == PlanActive && workflow.FinalPlanID == plan.ID:
			// Legacy plan-first approval commit: the plan says accepted, so repair
			// the workflow to match rather than asking the user to approve twice.
			workflow.Stage = PlanningExecution
			changedWorkflow = true
		case workflow.Stage == PlanningAwaitingPlanApproval && plan.Status == PlanRejected && workflow.FinalPlanID == plan.ID:
			// A legacy interrupted rejection did not persist the decision. Return
			// to the approval state so the user can make the decision explicitly.
			plan.Status = PlanAwaitingApproval
			plan.Revision++
			plan.UpdatedAt = time.Now().UTC()
			changedPlan = true
		}
		if changedPlan {
			if err := s.writePlanLocked(sessionID, *plan); err != nil {
				return nil, err
			}
			s.publishPlanEvent(sessionID, *plan)
		}
		if changedWorkflow {
			workflow.Revision++
			workflow.UpdatedAt = time.Now().UTC()
			if err := s.writePlanningLocked(sessionID, *workflow); err != nil {
				return nil, err
			}
			s.publishPlanningEvent(sessionID, *workflow)
		}
	}
	copy, err := clonePlanningWorkflow(*workflow)
	if err != nil {
		return nil, err
	}
	return &copy, nil

}

// ProposeRecommendation persists one recommendation and makes it an explicit
// approval gate. Only one recommendation may be awaiting a user decision at a
// time, keeping the workflow understandable and recoverable.
func (s *Store) ProposeRecommendation(sessionID string, recommendation PlanningRecommendation) (PlanningWorkflow, error) {
	if !validID(sessionID) {
		return PlanningWorkflow{}, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	workflow, err := s.loadPlanningLocked(sessionID)
	if err != nil {
		return PlanningWorkflow{}, err
	}
	if workflow.Stage != PlanningRecommendations {
		return PlanningWorkflow{}, fmt.Errorf("recommendations cannot be changed while planning stage is %s", workflow.Stage)
	}
	if pending := pendingRecommendation(workflow); pending != nil {
		return PlanningWorkflow{}, fmt.Errorf("recommendation %q is still awaiting the user's decision", pending.ID)
	}
	if len(workflow.Recommendations) >= 128 {
		return PlanningWorkflow{}, fmt.Errorf("planning workflow cannot contain more than 128 recommendations")
	}
	recommendation.Topic = strings.TrimSpace(recommendation.Topic)
	recommendation.Title = strings.TrimSpace(recommendation.Title)
	recommendation.Proposal = strings.TrimSpace(recommendation.Proposal)
	recommendation.Rationale = strings.TrimSpace(recommendation.Rationale)
	if recommendation.Topic == "" || recommendation.Title == "" || recommendation.Proposal == "" || recommendation.Rationale == "" {
		return PlanningWorkflow{}, fmt.Errorf("recommendation topic, title, proposal, and rationale are required")
	}
	for _, previous := range workflow.Recommendations {
		if previous.Status == RecommendationChangesRequested && recommendation.ReplacesID != previous.ID {
			return PlanningWorkflow{}, fmt.Errorf("recommendation %q has requested changes and must be revised with replaces_id before another recommendation is proposed", previous.ID)
		}
	}
	if recommendation.ReplacesID != "" {
		previous := findRecommendation(workflow, recommendation.ReplacesID)
		if previous == nil || (previous.Status != RecommendationRejected && previous.Status != RecommendationChangesRequested) {
			return PlanningWorkflow{}, fmt.Errorf("recommendation %q cannot be replaced; it must first be rejected or have changes requested", recommendation.ReplacesID)
		}
		previous.Status = RecommendationSuperseded
	}
	id, err := newID()
	if err != nil {
		return PlanningWorkflow{}, err
	}
	recommendation.ID = "rec-" + id
	recommendation.Status = RecommendationPending
	recommendation.CreatedAt = time.Now().UTC()
	recommendation.DecidedAt = nil
	recommendation.Feedback = ""
	workflow.Recommendations = append(workflow.Recommendations, recommendation)
	return s.persistPlanningLocked(sessionID, workflow)
}

func (s *Store) DecideRecommendation(sessionID, recommendationID string, action PlanningDecisionAction, feedback string) (PlanningWorkflow, error) {
	return s.DecideRecommendationAtRevision(sessionID, recommendationID, action, feedback, 0)
}

// DecideRecommendationAtRevision persists a recommendation decision only if
// the workflow is still at the revision displayed by the caller.
func (s *Store) DecideRecommendationAtRevision(sessionID, recommendationID string, action PlanningDecisionAction, feedback string, expectedRevision int) (PlanningWorkflow, error) {
	if !validID(sessionID) {
		return PlanningWorkflow{}, fmt.Errorf("invalid session id")
	}
	if action != PlanningAccept && action != PlanningReject && action != PlanningSuggestChanges {
		return PlanningWorkflow{}, fmt.Errorf("decision must be accept, reject, or suggest_changes")
	}
	feedback = strings.TrimSpace(feedback)
	if action == PlanningSuggestChanges && feedback == "" {
		return PlanningWorkflow{}, fmt.Errorf("feedback is required when suggesting changes")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	workflow, err := s.loadPlanningLocked(sessionID)
	if err != nil {
		return PlanningWorkflow{}, err
	}
	if expectedRevision > 0 && workflow.Revision != expectedRevision {
		return PlanningWorkflow{}, fmt.Errorf("%w: workflow is at revision %d, expected %d", ErrStaleRevision, workflow.Revision, expectedRevision)
	}
	if workflow.Stage != PlanningRecommendations {
		return PlanningWorkflow{}, fmt.Errorf("recommendation decisions are not expected during %s", workflow.Stage)
	}
	recommendation := findRecommendation(workflow, recommendationID)
	if recommendation == nil || recommendation.Status != RecommendationPending {
		return PlanningWorkflow{}, fmt.Errorf("recommendation %q is not awaiting a decision", recommendationID)
	}
	now := time.Now().UTC()
	recommendation.DecidedAt = &now
	recommendation.Feedback = feedback
	switch action {
	case PlanningAccept:
		recommendation.Status = RecommendationAccepted
	case PlanningReject:
		recommendation.Status = RecommendationRejected
	case PlanningSuggestChanges:
		recommendation.Status = RecommendationChangesRequested
	}
	workflow.Decisions = append(workflow.Decisions, PlanningDecision{RecommendationID: recommendationID, Action: action, Feedback: feedback, CreatedAt: now})
	return s.persistPlanningLocked(sessionID, workflow)
}

// FinalizeRecommendations closes the recommendation stage. Rejected
// recommendations are retained as explicit decisions but are not considered
// approved design input for the final plan.
func (s *Store) FinalizeRecommendations(sessionID string) (PlanningWorkflow, error) {
	if !validID(sessionID) {
		return PlanningWorkflow{}, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	workflow, err := s.loadPlanningLocked(sessionID)
	if err != nil {
		return PlanningWorkflow{}, err
	}
	if workflow.Stage != PlanningRecommendations {
		return PlanningWorkflow{}, fmt.Errorf("recommendations cannot be finalized during %s", workflow.Stage)
	}
	if len(workflow.Recommendations) == 0 {
		return PlanningWorkflow{}, fmt.Errorf("at least one recommendation must be reviewed before building the final plan")
	}
	accepted := 0
	for _, recommendation := range workflow.Recommendations {
		if recommendation.Status == RecommendationPending || recommendation.Status == RecommendationChangesRequested {
			return PlanningWorkflow{}, fmt.Errorf("recommendation %q still requires a decision or revision", recommendation.ID)
		}
		if recommendation.Status == RecommendationAccepted {
			accepted++
		}
	}
	if accepted == 0 {
		return PlanningWorkflow{}, fmt.Errorf("at least one recommendation must be accepted before building the final plan")
	}
	workflow.Stage = PlanningReadyForPlan
	return s.persistPlanningLocked(sessionID, workflow)
}

// DecidePlanApproval persists the user's decision on the proposed executable
// plan. Accept unlocks execution; reject returns to design recommendations;
// suggested changes keep accepted design decisions and request a new plan draft.
func (s *Store) DecidePlanApproval(sessionID string, action PlanningDecisionAction, feedback string) (Plan, PlanningWorkflow, error) {
	return s.DecidePlanApprovalAtRevision(sessionID, action, feedback, 0, 0)
}

// DecidePlanApprovalAtRevision applies the final-plan decision only when both
// the workflow and plan still match the caller's snapshot.
func (s *Store) DecidePlanApprovalAtRevision(sessionID string, action PlanningDecisionAction, feedback string, expectedWorkflowRevision, expectedPlanRevision int) (Plan, PlanningWorkflow, error) {
	if !validID(sessionID) {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("invalid session id")
	}
	if action != PlanningAccept && action != PlanningReject && action != PlanningSuggestChanges {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("decision must be accept, reject, or suggest_changes")
	}
	feedback = strings.TrimSpace(feedback)
	if action == PlanningSuggestChanges && feedback == "" {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("feedback is required when suggesting changes")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plan, err := s.loadPlanLocked(sessionID)
	if err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	if expectedPlanRevision > 0 && plan.Revision != expectedPlanRevision {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("%w: plan is at revision %d, expected %d", ErrStaleRevision, plan.Revision, expectedPlanRevision)
	}
	if plan.Status != PlanAwaitingApproval {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("implementation plan is not awaiting approval")
	}
	workflow, err := s.loadPlanningLocked(sessionID)
	if err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	if expectedWorkflowRevision > 0 && workflow.Revision != expectedWorkflowRevision {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("%w: workflow is at revision %d, expected %d", ErrStaleRevision, workflow.Revision, expectedWorkflowRevision)
	}
	if workflow.Stage != PlanningAwaitingPlanApproval || workflow.FinalPlanID != plan.ID {
		return Plan{}, PlanningWorkflow{}, fmt.Errorf("planning workflow does not match the proposed plan")
	}
	now := time.Now().UTC()
	plan.Revision++
	plan.UpdatedAt = now
	workflow.Revision++
	workflow.UpdatedAt = now
	switch action {
	case PlanningAccept:
		plan.Status = PlanActive
		workflow.Stage = PlanningExecution
		workflow.PlanFeedback = ""
	case PlanningReject:
		plan.Status = PlanRejected
		workflow.Stage = PlanningRecommendations
		workflow.PlanFeedback = feedback
		if workflow.PlanFeedback == "" {
			workflow.PlanFeedback = "The user rejected the final task breakdown without additional notes. Revisit the accepted recommendations, identify what may have been missed, and present any revised design recommendation before drafting another plan."
		}
	case PlanningSuggestChanges:
		plan.Status = PlanRejected
		workflow.Stage = PlanningReadyForPlan
		workflow.PlanFeedback = feedback
	}
	workflow.Decisions = append(workflow.Decisions, PlanningDecision{Action: action, Feedback: feedback, CreatedAt: now})
	if err := validatePlan(plan); err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	if err := validatePlanningWorkflow(workflow); err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	// Persist the decision/workflow first. LoadPlanningWorkflow repairs the
	// corresponding plan file if the process stops between these two writes.
	if err := s.writePlanningLocked(sessionID, *workflow); err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	// Publishing the workflow first wakes the TUI so it can reload and repair
	// the corresponding plan file if the process or disk write fails here.
	s.publishPlanningEvent(sessionID, *workflow)
	if err := s.writePlanLocked(sessionID, *plan); err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	s.publishPlanEvent(sessionID, *plan)
	planCopy, err := clonePlan(*plan)
	if err != nil {
		return Plan{}, PlanningWorkflow{}, err
	}
	workflowCopy, err := clonePlanningWorkflow(*workflow)
	return planCopy, workflowCopy, err
}

// CompletePlanningWorkflow marks the planning workflow complete once its
// approved implementation plan has independently verified every task.
func (s *Store) CompletePlanningWorkflow(sessionID string) error {
	if !validID(sessionID) {
		return fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	plan, err := s.loadPlanLocked(sessionID)
	if err != nil {
		return err
	}
	if plan.Status != PlanCompleted {
		return fmt.Errorf("implementation plan is not complete")
	}
	workflow, err := s.loadPlanningLocked(sessionID)
	if errors.Is(err, ErrPlanningNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if workflow.Stage == PlanningCompleted {
		return nil
	}
	if workflow.Stage != PlanningExecution {
		return fmt.Errorf("planning workflow is %s, not execution", workflow.Stage)
	}
	workflow.Stage = PlanningCompleted
	workflow.Revision++
	workflow.UpdatedAt = time.Now().UTC()
	if err := s.writePlanningLocked(sessionID, *workflow); err != nil {
		return err
	}
	s.publishPlanningEvent(sessionID, *workflow)
	return nil
}

// WaitForPlanningGate blocks a model request while a recommendation or the
// final plan awaits user approval. It remains cancellation-aware, but never
// invents or applies a decision after a restart.
func (s *Store) WaitForPlanningGate(ctx context.Context, sessionID string) error {
	if !validID(sessionID) {
		return fmt.Errorf("invalid session id")
	}
	events, unsubscribe := s.SubscribePlanEvents()
	defer unsubscribe()
	for {
		pending, err := s.planningGatePending(sessionID)
		if err != nil {
			return err
		}
		if !pending {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event, ok := <-events:
			if !ok {
				return fmt.Errorf("planning approval event subscription closed")
			}
			if event.SessionID != sessionID {
				continue
			}
		}
	}
}

func (s *Store) planningGatePending(sessionID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if workflow, err := s.loadPlanningLocked(sessionID); err == nil {
		if pendingRecommendation(workflow) != nil || workflow.Stage == PlanningAwaitingPlanApproval {
			return true, nil
		}
	} else if !errors.Is(err, ErrPlanningNotFound) {
		return false, err
	}
	plan, err := s.loadPlanLocked(sessionID)
	if err != nil && !errors.Is(err, ErrPlanNotFound) {
		return false, err
	}
	return plan != nil && plan.Status == PlanAwaitingApproval, nil
}

func (s *Store) persistPlanningLocked(sessionID string, workflow *PlanningWorkflow) (PlanningWorkflow, error) {
	workflow.Revision++
	workflow.UpdatedAt = time.Now().UTC()
	if err := validatePlanningWorkflow(workflow); err != nil {
		return PlanningWorkflow{}, err
	}
	if err := s.writePlanningLocked(sessionID, *workflow); err != nil {
		return PlanningWorkflow{}, err
	}
	s.publishPlanningEvent(sessionID, *workflow)
	return clonePlanningWorkflow(*workflow)
}

func (s *Store) loadPlanningLocked(sessionID string) (*PlanningWorkflow, error) {
	data, err := os.ReadFile(s.planningPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPlanningNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read planning workflow: %w", err)
	}
	var workflow PlanningWorkflow
	if err := json.Unmarshal(data, &workflow); err != nil {
		return nil, fmt.Errorf("decode planning workflow: %w", err)
	}
	if err := validatePlanningWorkflow(&workflow); err != nil {
		return nil, fmt.Errorf("validate planning workflow: %w", err)
	}
	return &workflow, nil
}

func (s *Store) writePlanningLocked(sessionID string, workflow PlanningWorkflow) error {
	data, err := json.MarshalIndent(workflow, "", "  ")
	if err != nil {
		return fmt.Errorf("encode planning workflow: %w", err)
	}
	if err := atomicWrite(s.planningPath(sessionID), data, 0o600); err != nil {
		return fmt.Errorf("persist planning workflow: %w", err)
	}
	return nil
}

func (s *Store) planningPath(sessionID string) string {
	return filepath.Join(s.dir, sessionID+".planning.json")
}

func validatePlanningWorkflow(workflow *PlanningWorkflow) error {
	if workflow.Version != planningVersion {
		return fmt.Errorf("unsupported planning workflow version %d", workflow.Version)
	}
	if !strings.HasPrefix(workflow.ID, "planning-") || !validID(strings.TrimPrefix(workflow.ID, "planning-")) {
		return fmt.Errorf("planning workflow id must be generated")
	}
	workflow.Objective = strings.TrimSpace(workflow.Objective)
	if workflow.Objective == "" || workflow.Revision < 1 {
		return fmt.Errorf("planning objective and positive revision are required")
	}
	switch workflow.Stage {
	case PlanningRecommendations, PlanningReadyForPlan, PlanningAwaitingPlanApproval, PlanningExecution, PlanningCompleted, PlanningCancelled:
	default:
		return fmt.Errorf("invalid planning stage %q", workflow.Stage)
	}
	if len(workflow.Recommendations) > 128 || len(workflow.Decisions) > 512 {
		return fmt.Errorf("planning workflow exceeds its recommendation or decision limit")
	}
	seen := make(map[string]struct{}, len(workflow.Recommendations))
	pending := 0
	revisionRequests := 0
	for i := range workflow.Recommendations {
		recommendation := &workflow.Recommendations[i]
		recommendation.ID = strings.TrimSpace(recommendation.ID)
		if recommendation.ID == "" || strings.TrimSpace(recommendation.Topic) == "" || strings.TrimSpace(recommendation.Title) == "" || strings.TrimSpace(recommendation.Proposal) == "" || strings.TrimSpace(recommendation.Rationale) == "" {
			return fmt.Errorf("recommendation %d requires an id, topic, title, proposal, and rationale", i+1)
		}
		if _, exists := seen[recommendation.ID]; exists {
			return fmt.Errorf("duplicate recommendation id %q", recommendation.ID)
		}
		seen[recommendation.ID] = struct{}{}
		switch recommendation.Status {
		case RecommendationPending:
			pending++
		case RecommendationAccepted, RecommendationRejected, RecommendationChangesRequested, RecommendationSuperseded:
		default:
			return fmt.Errorf("recommendation %q has invalid status %q", recommendation.ID, recommendation.Status)
		}
		if recommendation.Status == RecommendationChangesRequested {
			revisionRequests++
			if strings.TrimSpace(recommendation.Feedback) == "" {
				return fmt.Errorf("recommendation %q requires feedback when changes are requested", recommendation.ID)
			}
		}
	}
	if pending > 1 {
		return fmt.Errorf("only one recommendation may await approval at a time")
	}
	if revisionRequests > 1 {
		return fmt.Errorf("only one recommendation may require revision at a time")
	}
	if workflow.Stage == PlanningAwaitingPlanApproval && strings.TrimSpace(workflow.FinalPlanID) == "" {
		return fmt.Errorf("a proposed final plan id is required while awaiting plan approval")
	}
	return nil
}

func lastPlanDecision(workflow *PlanningWorkflow) PlanningDecisionAction {
	if workflow == nil {
		return ""
	}
	for index := len(workflow.Decisions) - 1; index >= 0; index-- {
		decision := workflow.Decisions[index]
		if decision.RecommendationID == "" {
			return decision.Action
		}
	}
	return ""
}

// RecommendationNeedingRevision returns the single recommendation whose
// feedback must be incorporated into a replacement proposal. A changes-requested
// recommendation is closed; it is deliberately not treated as awaiting approval.
func RecommendationNeedingRevision(workflow *PlanningWorkflow) *PlanningRecommendation {
	if workflow == nil {
		return nil
	}
	for index := range workflow.Recommendations {
		if workflow.Recommendations[index].Status == RecommendationChangesRequested {
			return &workflow.Recommendations[index]
		}
	}
	return nil
}

func pendingRecommendation(workflow *PlanningWorkflow) *PlanningRecommendation {
	if workflow == nil {
		return nil
	}
	for index := range workflow.Recommendations {
		if workflow.Recommendations[index].Status == RecommendationPending {
			return &workflow.Recommendations[index]
		}
	}
	return nil
}

func findRecommendation(workflow *PlanningWorkflow, id string) *PlanningRecommendation {
	for index := range workflow.Recommendations {
		if workflow.Recommendations[index].ID == id {
			return &workflow.Recommendations[index]
		}
	}
	return nil
}

func clonePlanningWorkflow(workflow PlanningWorkflow) (PlanningWorkflow, error) {
	data, err := json.Marshal(workflow)
	if err != nil {
		return PlanningWorkflow{}, err
	}
	var copy PlanningWorkflow
	if err := json.Unmarshal(data, &copy); err != nil {
		return PlanningWorkflow{}, err
	}
	return copy, nil
}

// PlanningContext is a bounded, model-facing description of the current
// recommendation/approval stage. It is refreshed independently of chat history.
func PlanningContext(workflow *PlanningWorkflow, maxBytes int) string {
	if workflow == nil {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 8 * 1024
	}
	var b strings.Builder
	fmt.Fprintf(&b, "DURABLE PLANNING WORKFLOW (revision %d; stage: %s)\n", workflow.Revision, workflow.Stage)
	fmt.Fprintf(&b, "Objective: %s\n", workflow.Objective)
	switch workflow.Stage {
	case PlanningRecommendations:
		if pending := pendingRecommendation(workflow); pending != nil {
			fmt.Fprintf(&b, "RECOMMENDATION %s IS AWAITING THE USER. Do not propose another recommendation or begin implementation.\n", pending.ID)
		} else if revision := RecommendationNeedingRevision(workflow); revision != nil {
			fmt.Fprintf(&b, "REVISION REQUIRED: recommendation %s (%s) was closed because the user requested changes. It is NOT awaiting confirmation.\n", revision.ID, revision.Title)
			fmt.Fprintf(&b, "User feedback: %s\n", revision.Feedback)
			fmt.Fprintf(&b, "Before drafting the replacement, perform any read-only workspace inspection or web research needed to evaluate the user's feedback. You may use list_files, search_files, read_file (including rereading current file contents with offset/limit), git_status, git_diff, planning_get, plan_get, and enabled web research tools. Earlier reads are not cached snapshots; reread when freshness, completeness, user feedback, or verification requires it. Do not use shell execution or workspace-mutation tools during recommendation review. After any necessary investigation, the replacement MUST be a tool call to planning_propose_recommendation with replaces_id=%q. Submit a revised proposal that explicitly incorporates the feedback. Do not wait for confirmation of the old proposal, do not answer with narration instead of the replacement tool call, and do not move to another recommendation or task until the revised proposal has been persisted. The revised proposal will then be presented to the user for a new decision.\n", revision.ID)
		} else {
			accepted := 0
			rejected := 0
			for _, recommendation := range workflow.Recommendations {
				switch recommendation.Status {
				case RecommendationAccepted:
					accepted++
				case RecommendationRejected, RecommendationSuperseded:
					rejected++
				}
			}
			if accepted > 0 {
				b.WriteString("ALL CURRENT RECOMMENDATIONS HAVE BEEN REVIEWED. The user's latest decision is already persisted; do not ask the user to repeat or confirm acceptance. Accepted recommendations are approved design input; rejected recommendations are closed and are not approved design input. Assess whether another material, independent design recommendation remains. If so, present it next with planning_propose_recommendation; do not repeat an accepted or rejected recommendation. When no further material recommendation remains, immediately call planning_finalize_recommendations and then create the final implementation plan with plan_create. Do not stop after narrating that you will proceed, and do not wait for another user instruction to create the plan. The final plan is still a separate approval gate.\n")
			} else if rejected > 0 {
				b.WriteString("NO RECOMMENDATION HAS BEEN ACCEPTED. The user's latest rejection is already persisted; do not ask them to repeat it. Reconsider the rejected proposals and present the next materially useful alternative with planning_propose_recommendation. Do not finalize because at least one accepted design recommendation is required. If no meaningful alternative remains, explain the specific unresolved decision and ask for direction.\n")
			} else {
				b.WriteString("You are in the recommendation stage. Investigate and propose one meaningful technical/design recommendation at a time using planning_propose_recommendation. Wait for the user's decision on the currently pending recommendation. Once the decision is persisted, continue the workflow automatically; never ask the user to repeat or confirm a recorded decision. A rejected recommendation is closed and is not approved design input. Recommendations marked accepted are approved design input. Do not create the implementation plan or modify workspace files until all material recommendations have been reviewed and at least one has been accepted.\n")
			}
		}
		if workflow.PlanFeedback != "" {
			fmt.Fprintf(&b, "Feedback on the previous final plan to incorporate before drafting again: %s\n", workflow.PlanFeedback)
		}
	case PlanningReadyForPlan:
		b.WriteString("All recommendations have been reviewed and the user's decisions are already persisted. Immediately build or revise the final implementation plan using only accepted recommendations and the user's recorded feedback. Call plan_create now; do not merely narrate that you are ready, and do not wait for another user instruction to create the plan. Do not modify workspace files. The submitted final plan will wait for separate user approval.\n")
		if workflow.PlanFeedback != "" {
			fmt.Fprintf(&b, "Final-plan feedback to incorporate: %s\n", workflow.PlanFeedback)
		}
	case PlanningAwaitingPlanApproval:
		b.WriteString("THE FINAL IMPLEMENTATION PLAN IS AWAITING USER APPROVAL. Do not start tasks, modify files, or execute commands. Wait for the user's decision.\n")
	case PlanningExecution:
		b.WriteString("The final implementation plan has been approved. The user's acceptance is already persisted; do not ask them to confirm it again. Retrieve the plan, start the next eligible task with plan_start_task, and execute its tasks in dependency order. If a material change to architecture, scope, task breakdown, or dependencies becomes necessary, stop before making that change, explain it to the user, and wait for explicit direction. Do not attempt to alter the approved baseline through plan mutation tools.\n")
	case PlanningCompleted:
		b.WriteString("The planning workflow is complete. Do not reopen or repeat the plan.\n")
	case PlanningCancelled:
		b.WriteString("The planning workflow is cancelled. Do not continue implementation.\n")
	}
	if len(workflow.Recommendations) > 0 {
		b.WriteString("\nRECOMMENDATION DECISIONS:\n")
		start := max(0, len(workflow.Recommendations)-12)
		for _, recommendation := range workflow.Recommendations[start:] {
			fmt.Fprintf(&b, "- %s [%s] %s: %s\n", recommendation.ID, recommendation.Status, recommendation.Title, recommendation.Proposal)
			if recommendation.Feedback != "" {
				fmt.Fprintf(&b, "  User feedback: %s\n", recommendation.Feedback)
			}
		}
	}
	if len(workflow.Decisions) > 0 {
		b.WriteString("\nRECENT USER DECISIONS:\n")
		start := max(0, len(workflow.Decisions)-8)
		for _, decision := range workflow.Decisions[start:] {
			fmt.Fprintf(&b, "- %s %s %s\n", decision.RecommendationID, decision.Action, decision.Feedback)
		}
	}
	value := b.String()
	const notice = "\n[Planning context truncated; reload planning_get for details.]"
	if len(value) > maxBytes {
		cut := max(0, maxBytes-len(notice))
		for cut > 0 && !utf8.ValidString(value[:cut]) {
			cut--
		}
		value = value[:cut] + notice
	}
	return value
}
