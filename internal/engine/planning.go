package engine

import "time"

// PlanningStage is the durable stage of a session's recommendation workflow.
type PlanningStage string

const (
	PlanningStageRecommendations      PlanningStage = "recommendations"
	PlanningStageReadyForPlan         PlanningStage = "ready_for_plan"
	PlanningStageAwaitingPlanApproval PlanningStage = "awaiting_plan_approval"
	PlanningStageExecution            PlanningStage = "execution"
	PlanningStageCompleted            PlanningStage = "completed"
	PlanningStageCancelled            PlanningStage = "cancelled"
)

// PlanningDecisionAction is a user decision for a recommendation or final plan.
type PlanningDecisionAction string

const (
	PlanningDecisionAccept         PlanningDecisionAction = "accept"
	PlanningDecisionReject         PlanningDecisionAction = "reject"
	PlanningDecisionSuggestChanges PlanningDecisionAction = "suggest_changes"
)

// RecommendationStatus describes the durable review state of a recommendation.
type RecommendationStatus string

const (
	RecommendationPending          RecommendationStatus = "pending"
	RecommendationAccepted         RecommendationStatus = "accepted"
	RecommendationRejected         RecommendationStatus = "rejected"
	RecommendationChangesRequested RecommendationStatus = "changes_requested"
	RecommendationSuperseded       RecommendationStatus = "superseded"
)

// PlanningRecommendation is a transport-neutral, durable design recommendation.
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

// PlanningDecision is an immutable record of one recommendation or plan decision.
type PlanningDecision struct {
	RecommendationID string                 `json:"recommendation_id,omitempty"`
	Action           PlanningDecisionAction `json:"action"`
	Feedback         string                 `json:"feedback,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
}

// PlanningWorkflow is the durable design/recommendation stage for a session.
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

// PlanStatus is the durable lifecycle status of an implementation plan.
type PlanStatus string

const (
	PlanStatusActive           PlanStatus = "active"
	PlanStatusPaused           PlanStatus = "paused"
	PlanStatusCompleted        PlanStatus = "completed"
	PlanStatusCancelled        PlanStatus = "cancelled"
	PlanStatusAwaitingApproval PlanStatus = "awaiting_approval"
	PlanStatusRejected         PlanStatus = "rejected"
)

// PlanTaskStatus is the execution status of one implementation task.
type PlanTaskStatus string

const (
	PlanTaskPending    PlanTaskStatus = "pending"
	PlanTaskInProgress PlanTaskStatus = "in_progress"
	PlanTaskBlocked    PlanTaskStatus = "blocked"
	PlanTaskCompleted  PlanTaskStatus = "completed"
)

// PlanTask is an execution task in the durable implementation plan.
type PlanTask struct {
	ID                 string         `json:"id"`
	Title              string         `json:"title"`
	Description        string         `json:"description,omitempty"`
	AcceptanceCriteria []string       `json:"acceptance_criteria,omitempty"`
	DependsOn          []string       `json:"depends_on,omitempty"`
	Status             PlanTaskStatus `json:"status"`
	Notes              string         `json:"notes,omitempty"`
	Verification       string         `json:"verification,omitempty"`
	AffectedFiles      []string       `json:"affected_files,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	StartedAt          *time.Time     `json:"started_at,omitempty"`
	CompletedAt        *time.Time     `json:"completed_at,omitempty"`
}

// PlanDecision is an accepted design decision carried into the final plan.
type PlanDecision struct {
	ID              string    `json:"id"`
	Decision        string    `json:"decision"`
	Rationale       string    `json:"rationale"`
	AffectedTaskIDs []string  `json:"affected_task_ids,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// PlanTaskAmendment is one targeted edit in an amendment request.
// Pointer fields distinguish omission from an intentionally empty value.
type PlanTaskAmendment struct {
	TaskID             string    `json:"task_id"`
	Title              *string   `json:"title,omitempty"`
	Description        *string   `json:"description,omitempty"`
	AcceptanceCriteria *[]string `json:"acceptance_criteria,omitempty"`
	DependsOn          *[]string `json:"depends_on,omitempty"`
	CheckpointNotes    string    `json:"checkpoint_notes,omitempty"`
}

// PlanAmendmentInput is an explicit, auditable change to an approved plan.
type PlanAmendmentInput struct {
	Reason        string              `json:"reason"`
	Summary       string              `json:"summary"`
	Title         *string             `json:"title,omitempty"`
	Objective     *string             `json:"objective,omitempty"`
	AddTasks      []PlanTask          `json:"add_tasks,omitempty"`
	UpdateTasks   []PlanTaskAmendment `json:"update_tasks,omitempty"`
	RemoveTaskIDs []string            `json:"remove_task_ids,omitempty"`
}

// PlanTaskAmendmentRecord preserves both sides of an amended task.
type PlanTaskAmendmentRecord struct {
	TaskID string   `json:"task_id"`
	Before PlanTask `json:"before"`
	After  PlanTask `json:"after"`
}

// PlanAmendment records a revision and the exact changes made to a plan.
type PlanAmendment struct {
	ID              string                    `json:"id"`
	Revision        int                       `json:"revision"`
	Reason          string                    `json:"reason"`
	Summary         string                    `json:"summary"`
	TitleBefore     string                    `json:"title_before,omitempty"`
	TitleAfter      string                    `json:"title_after,omitempty"`
	ObjectiveBefore string                    `json:"objective_before,omitempty"`
	ObjectiveAfter  string                    `json:"objective_after,omitempty"`
	AddedTasks      []PlanTask                `json:"added_tasks,omitempty"`
	UpdatedTasks    []PlanTaskAmendmentRecord `json:"updated_tasks,omitempty"`
	RemovedTasks    []PlanTask                `json:"removed_tasks,omitempty"`
	CreatedAt       time.Time                 `json:"created_at"`
}

// ImplementationPlan is the authoritative task breakdown and its amendment history.
type ImplementationPlan struct {
	Version    int             `json:"version"`
	ID         string          `json:"id"`
	Revision   int             `json:"revision"`
	Title      string          `json:"title"`
	Objective  string          `json:"objective"`
	Status     PlanStatus      `json:"status"`
	Tasks      []PlanTask      `json:"tasks"`
	Decisions  []PlanDecision  `json:"decisions,omitempty"`
	Amendments []PlanAmendment `json:"amendments,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// PlanningSnapshot joins the durable workflow and plan for one session.
// Workflow and Plan are nil until their respective records are created.
type PlanningSnapshot struct {
	SessionID string              `json:"session_id"`
	Workflow  *PlanningWorkflow   `json:"workflow,omitempty"`
	Plan      *ImplementationPlan `json:"plan,omitempty"`
}

type GetPlanningSnapshotRequest struct {
	SessionID string `json:"session_id"`
}

// DecideRecommendationRequest applies a decision only against the workflow revision
// returned by the planning snapshot the user reviewed.
type DecideRecommendationRequest struct {
	SessionID                string                 `json:"session_id"`
	RecommendationID         string                 `json:"recommendation_id"`
	ExpectedWorkflowRevision int                    `json:"expected_workflow_revision"`
	Action                   PlanningDecisionAction `json:"action"`
	Feedback                 string                 `json:"feedback,omitempty"`
}

// DecidePlanApprovalRequest applies the final-plan decision only against the
// exact workflow and plan revisions reviewed by the user.
type DecidePlanApprovalRequest struct {
	SessionID                string                 `json:"session_id"`
	ExpectedWorkflowRevision int                    `json:"expected_workflow_revision"`
	ExpectedPlanRevision     int                    `json:"expected_plan_revision"`
	Action                   PlanningDecisionAction `json:"action"`
	Feedback                 string                 `json:"feedback,omitempty"`
}

// AmendPlanRequest applies an amendment only against the reviewed plan revision.
type AmendPlanRequest struct {
	SessionID            string             `json:"session_id"`
	ExpectedPlanRevision int                `json:"expected_plan_revision"`
	Input                PlanAmendmentInput `json:"amendment"`
}

// SetPlanStatusRequest applies a status transition only against the reviewed plan revision.
type SetPlanStatusRequest struct {
	SessionID            string     `json:"session_id"`
	ExpectedPlanRevision int        `json:"expected_plan_revision"`
	Status               PlanStatus `json:"status"`
}
