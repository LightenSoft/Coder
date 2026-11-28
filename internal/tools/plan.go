package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

type planningStartInput struct {
	Objective string `json:"objective" description:"The user's intended outcome for this planning workflow."`
}

type planningRecommendationInput struct {
	Topic         string   `json:"topic" description:"Decision area, such as architecture, persistence, API design, execution order, or testing."`
	Title         string   `json:"title" description:"Concise name for the recommendation."`
	Proposal      string   `json:"proposal" description:"The proposed approach in concrete terms."`
	Rationale     string   `json:"rationale" description:"Why this approach is recommended and its trade-offs."`
	Alternatives  []string `json:"alternatives,omitempty" description:"Meaningful alternatives considered."`
	Impact        []string `json:"impact,omitempty" description:"Expected consequences, risks, and implementation implications."`
	AffectedAreas []string `json:"affected_areas,omitempty" description:"Components or areas of the codebase affected."`
	ReplacesID    string   `json:"replaces_id,omitempty" description:"Prior rejected or changes-requested recommendation being replaced."`
}

type planTaskInput struct {
	ID                 string   `json:"id,omitempty" description:"Stable task ID. Optional; Coder generates one when omitted."`
	Title              string   `json:"title" description:"Short imperative task title."`
	Description        string   `json:"description,omitempty" description:"Implementation details and expected outcome."`
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty" description:"Observable conditions that must be satisfied before completion."`
	DependsOn          []string `json:"depends_on,omitempty" description:"Task IDs that must be completed first."`
}

type planCreateInput struct {
	Title     string          `json:"title" description:"Short name for the implementation plan."`
	Objective string          `json:"objective" description:"User-facing outcome this plan is intended to deliver."`
	Tasks     []planTaskInput `json:"tasks" description:"Ordered implementation tasks. Include stable IDs when dependencies refer to other tasks."`
}

type planUpdateInput struct {
	Title     *string `json:"title,omitempty" description:"Replacement plan title."`
	Objective *string `json:"objective,omitempty" description:"Replacement plan objective."`
}

type planAddTaskInput struct {
	ID                 string   `json:"id,omitempty" description:"Stable task ID. Optional; Coder generates one when omitted."`
	Title              string   `json:"title" description:"Short imperative task title."`
	Description        string   `json:"description,omitempty" description:"Implementation details and expected outcome."`
	AcceptanceCriteria []string `json:"acceptance_criteria,omitempty" description:"Observable conditions that must be satisfied before completion."`
	DependsOn          []string `json:"depends_on,omitempty" description:"Task IDs that must be completed first."`
}

type planAmendTaskInput struct {
	TaskID             string    `json:"task_id" description:"Existing task ID to revise."`
	Title              *string   `json:"title,omitempty" description:"Replacement task title."`
	Description        *string   `json:"description,omitempty" description:"Replacement implementation description."`
	AcceptanceCriteria *[]string `json:"acceptance_criteria,omitempty" description:"Replacement acceptance criteria."`
	DependsOn          *[]string `json:"depends_on,omitempty" description:"Replacement dependency IDs."`
	CheckpointNotes    string    `json:"checkpoint_notes,omitempty" description:"Required when structurally changing an in-progress task. State what is complete, what remains, and how partial work is preserved."`
}

type planAmendInput struct {
	Reason        string               `json:"reason" description:"The user's explicit reason for changing the approved plan."`
	Summary       string               `json:"summary" description:"Concise description of the combined plan changes."`
	Title         *string              `json:"title,omitempty" description:"Optional revised plan title."`
	Objective     *string              `json:"objective,omitempty" description:"Optional revised plan objective."`
	AddTasks      []planTaskInput      `json:"add_tasks,omitempty" description:"New tasks to append to the plan."`
	UpdateTasks   []planAmendTaskInput `json:"update_tasks,omitempty" description:"Structural changes to existing pending/blocked tasks. In-progress tasks require checkpoint_notes."`
	RemoveTaskIDs []string             `json:"remove_task_ids,omitempty" description:"Pending or blocked tasks to remove. Completed and in-progress tasks cannot be removed."`
}

type planUnblockTaskInput struct {
	TaskID string `json:"task_id" description:"ID of the blocked task."`
	Notes  string `json:"notes,omitempty" description:"What changed to resolve the blocker."`
}

type planUpdateTaskInput struct {
	TaskID             string    `json:"task_id" description:"ID of the task to update."`
	Title              *string   `json:"title,omitempty" description:"Replacement task title."`
	Description        *string   `json:"description,omitempty" description:"Replacement task description."`
	Notes              *string   `json:"notes,omitempty" description:"Durable implementation findings or progress notes for this task."`
	AcceptanceCriteria *[]string `json:"acceptance_criteria,omitempty" description:"Replacement acceptance criteria."`
	DependsOn          *[]string `json:"depends_on,omitempty" description:"Replacement dependency IDs."`
}

type planTaskActionInput struct {
	TaskID string `json:"task_id" description:"ID of the task to change."`
}

type planCompleteTaskInput struct {
	TaskID        string   `json:"task_id" description:"ID of the task to complete."`
	Verification  string   `json:"verification" description:"Concrete evidence that all acceptance criteria passed, including commands run and their results."`
	AffectedFiles []string `json:"affected_files,omitempty" description:"Workspace-relative files changed for this task."`
}

type planBlockTaskInput struct {
	TaskID string `json:"task_id" description:"ID of the task to block."`
	Reason string `json:"reason" description:"Specific reason the task cannot proceed."`
}

type planDecisionInput struct {
	Decision        string   `json:"decision" description:"Architectural or implementation decision."`
	Rationale       string   `json:"rationale" description:"Why this decision was made and relevant trade-offs."`
	AffectedTaskIDs []string `json:"affected_task_ids,omitempty" description:"Related task IDs."`
}

func (r *Registry) addPlanTools(agent *agentic.Agent) error {
	if r.plans == nil {
		return nil
	}
	if err := addAuto(agent, "planning_start", "Start or retrieve the durable recommendation-first planning workflow for a multi-step request. Do this after inspecting the relevant codebase and before creating any implementation plan. The user must review recommendations before the final plan is built.", func(ctx context.Context, in planningStartInput) (session.PlanningWorkflow, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.PlanningWorkflow{}, err
		}
		return r.plans.StartPlanning(id, in.Objective)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "planning_get", "Retrieve the durable planning workflow, recommendation decisions, and feedback. Call after context compaction or recovery before proceeding.", func(ctx context.Context, _ emptyInput) (*session.PlanningWorkflow, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return nil, err
		}
		return r.plans.LoadPlanningWorkflow(id)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "planning_propose_recommendation", "Present ONE meaningful design or technical recommendation for explicit user review. The next model request waits while this recommendation is actually pending. Never approve a recommendation yourself. Once the user decision is persisted, continue automatically: inspect planning_get, assess whether another material recommendation is needed, and otherwise finalize reviewed recommendations and create the final plan. Never ask the user to repeat or confirm a recorded decision. If the user requested changes, the previous proposal is closed: immediately submit its revised replacement with replaces_id set to the previous recommendation ID, incorporate the user's feedback explicitly, and do not say you are waiting for confirmation of the old proposal.", func(ctx context.Context, in planningRecommendationInput) (session.PlanningWorkflow, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.PlanningWorkflow{}, err
		}
		return r.plans.ProposeRecommendation(id, session.PlanningRecommendation{
			Topic: in.Topic, Title: in.Title, Proposal: in.Proposal, Rationale: in.Rationale,
			Alternatives: in.Alternatives, Impact: in.Impact, AffectedAreas: in.AffectedAreas, ReplacesID: in.ReplacesID,
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "planning_finalize_recommendations", "Finish the recommendation stage once no further material recommendation remains, all current recommendations have explicit user decisions, and at least one recommendation was accepted. This unlocks construction of the final implementation plan; it does not approve that plan.", func(ctx context.Context, _ emptyInput) (session.PlanningWorkflow, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.PlanningWorkflow{}, err
		}
		return r.plans.FinalizeRecommendations(id)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_create", "Create the FINAL durable implementation plan only after planning_finalize_recommendations has been called. It is persisted as awaiting user approval; execution is blocked until the user accepts it. Build it from accepted recommendations and user feedback, with task IDs, dependencies, acceptance criteria, and realistic verification.", func(ctx context.Context, in planCreateInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		workflow, err := r.plans.LoadPlanningWorkflow(id)
		if err != nil {
			return session.Plan{}, fmt.Errorf("load planning workflow before creating final plan: %w", err)
		}
		if workflow.Stage != session.PlanningReadyForPlan {
			return session.Plan{}, fmt.Errorf("final plan cannot be created during planning stage %s; obtain user decisions and finalize recommendations first", workflow.Stage)
		}
		tasks := make([]session.PlanTask, 0, len(in.Tasks))
		for _, task := range in.Tasks {
			tasks = append(tasks, session.PlanTask{
				ID: task.ID, Title: task.Title, Description: task.Description,
				AcceptanceCriteria: task.AcceptanceCriteria, DependsOn: task.DependsOn,
			})
		}
		return r.plans.CreatePlan(id, session.Plan{Title: in.Title, Objective: in.Objective, Tasks: tasks})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_get", "Retrieve the complete durable implementation plan, current revision, task statuses, acceptance criteria, verification evidence, and architectural decisions. Call this after context compaction or recovery when plan details are needed.", func(ctx context.Context, _ emptyInput) (*session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return nil, err
		}
		return r.plans.LoadPlan(id)
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_amend", "Apply an explicit user-requested amendment to an approved active or paused plan. Use this whenever the user changes scope, architecture, objectives, task definitions, dependencies, or requests additional/removal of pending work. Approval of the original plan does not prevent amendments. Preserve completed tasks exactly. Pending and blocked tasks may be updated or removed. Structural changes to an in-progress task require checkpoint_notes describing completed partial work; the task is safely returned to pending. Keep dependencies valid. Provide a clear reason and summary. Record the complete amendment history and continue implementation using the new plan revision; do not ask for another approval when the user explicitly requested the amendment.", func(ctx context.Context, in planAmendInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		added := make([]session.PlanTask, 0, len(in.AddTasks))
		for _, task := range in.AddTasks {
			added = append(added, session.PlanTask{
				ID: task.ID, Title: task.Title, Description: task.Description,
				AcceptanceCriteria: task.AcceptanceCriteria, DependsOn: task.DependsOn,
			})
		}
		updated := make([]session.PlanTaskAmendment, 0, len(in.UpdateTasks))
		for _, task := range in.UpdateTasks {
			updated = append(updated, session.PlanTaskAmendment{
				TaskID: task.TaskID, Title: task.Title, Description: task.Description,
				AcceptanceCriteria: task.AcceptanceCriteria, DependsOn: task.DependsOn,
				CheckpointNotes: task.CheckpointNotes,
			})
		}
		return r.plans.AmendPlan(id, session.PlanAmendmentInput{
			Reason: in.Reason, Summary: in.Summary, Title: in.Title, Objective: in.Objective,
			AddTasks: added, UpdateTasks: updated, RemoveTaskIDs: in.RemoveTaskIDs,
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_update", "Legacy plan metadata update. For explicit user-requested title or objective changes, use plan_amend with a reason and summary; ordinary implementation progress belongs in task notes.", func(ctx context.Context, in planUpdateInput) (session.Plan, error) {
		if _, err := sessionID(ctx); err != nil {
			return session.Plan{}, err
		}
		if in.Title != nil || in.Objective != nil {
			return session.Plan{}, fmt.Errorf("use plan_amend with a reason and summary for user-requested plan title or objective changes")
		}
		return session.Plan{}, fmt.Errorf("no plan metadata changes supplied; use plan_amend for explicit user-requested scope changes")
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_add_task", "Legacy task-addition tool. Use plan_amend to add tasks to an approved plan when the user explicitly requests the change; no second plan approval is required for that user-directed amendment.", func(ctx context.Context, in planAddTaskInput) (session.Plan, error) {
		return session.Plan{}, fmt.Errorf("use plan_amend to add a task and record the user-requested amendment")
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_update_task", "Update implementation progress notes only. For user-requested changes to title, description, acceptance criteria, or dependencies, use plan_amend so the scope change is revisioned and audited.", func(ctx context.Context, in planUpdateTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		if in.Title != nil || in.Description != nil || in.AcceptanceCriteria != nil || in.DependsOn != nil {
			return session.Plan{}, fmt.Errorf("use plan_amend for user-requested task scope changes so the change is recorded in amendment history")
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if err := ensurePlanMutable(plan); err != nil {
				return err
			}
			task := findPlanTask(plan, in.TaskID)
			if task == nil {
				return fmt.Errorf("unknown task %q", in.TaskID)
			}
			if task.Status == session.TaskCompleted {
				return fmt.Errorf("completed task %q is immutable", in.TaskID)
			}
			if in.Title != nil {
				task.Title = strings.TrimSpace(*in.Title)
			}
			if in.Description != nil {
				task.Description = strings.TrimSpace(*in.Description)
			}
			if in.Notes != nil {
				task.Notes = strings.TrimSpace(*in.Notes)
			}
			if in.AcceptanceCriteria != nil {
				task.AcceptanceCriteria = *in.AcceptanceCriteria
			}
			if in.DependsOn != nil {
				task.DependsOn = *in.DependsOn
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_start_task", "Mark a pending task as in progress before starting implementation. Dependencies must already be completed and only one task may be active at a time.", func(ctx context.Context, in planTaskActionInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if plan.Status != session.PlanActive {
				return fmt.Errorf("plan is %s; resume it before starting work", plan.Status)
			}
			task := findPlanTask(plan, in.TaskID)
			if task == nil {
				return fmt.Errorf("unknown task %q", in.TaskID)
			}
			if task.Status != session.TaskPending {
				return fmt.Errorf("task %q must be pending to start (currently %s)", in.TaskID, task.Status)
			}
			for _, other := range plan.Tasks {
				if other.Status == session.TaskInProgress {
					return fmt.Errorf("task %q is already in progress", other.ID)
				}
			}
			for _, dependency := range task.DependsOn {
				dep := findPlanTask(plan, dependency)
				if dep == nil || dep.Status != session.TaskCompleted {
					return fmt.Errorf("task %q depends on unfinished task %q", task.ID, dependency)
				}
			}
			now := time.Now().UTC()
			task.Status, task.StartedAt = session.TaskInProgress, &now
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_complete_task", "Mark a task complete only after independently verifying every acceptance criterion. Verification evidence is mandatory; never mark a task complete based only on intention or an unverified claim.", func(ctx context.Context, in planCompleteTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		if strings.TrimSpace(in.Verification) == "" {
			return session.Plan{}, fmt.Errorf("verification evidence is required")
		}
		updated, err := r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if plan.Status != session.PlanActive {
				return fmt.Errorf("cannot complete a task while the plan is %s", plan.Status)
			}
			task := findPlanTask(plan, in.TaskID)
			if task == nil {
				return fmt.Errorf("unknown task %q", in.TaskID)
			}
			if task.Status != session.TaskInProgress {
				return fmt.Errorf("task %q must be in progress before it can be completed", in.TaskID)
			}
			for _, dependency := range task.DependsOn {
				dep := findPlanTask(plan, dependency)
				if dep == nil || dep.Status != session.TaskCompleted {
					return fmt.Errorf("dependency %q is not complete", dependency)
				}
			}
			now := time.Now().UTC()
			task.Status, task.CompletedAt = session.TaskCompleted, &now
			task.Verification, task.AffectedFiles = strings.TrimSpace(in.Verification), in.AffectedFiles
			allComplete := true
			for _, candidate := range plan.Tasks {
				if candidate.Status != session.TaskCompleted {
					allComplete = false
					break
				}
			}
			if allComplete {
				plan.Status = session.PlanCompleted
			}
			return nil
		})
		if err != nil {
			return session.Plan{}, err
		}
		if updated.Status == session.PlanCompleted {
			if err := r.plans.CompletePlanningWorkflow(id); err != nil {
				return session.Plan{}, err
			}
		}
		return updated, nil
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_block_task", "Mark a task blocked when progress cannot safely continue. Record the concrete blocker and what is needed to unblock it.", func(ctx context.Context, in planBlockTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		if strings.TrimSpace(in.Reason) == "" {
			return session.Plan{}, fmt.Errorf("a blocker reason is required")
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if plan.Status != session.PlanActive {
				return fmt.Errorf("cannot change task state while the plan is %s", plan.Status)
			}
			task := findPlanTask(plan, in.TaskID)
			if task == nil {
				return fmt.Errorf("unknown task %q", in.TaskID)
			}
			if task.Status == session.TaskCompleted {
				return fmt.Errorf("completed task %q cannot be blocked", in.TaskID)
			}
			task.Status, task.Notes = session.TaskBlocked, strings.TrimSpace(in.Reason)
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_unblock_task", "Return a blocked task to pending after its blocker has been resolved. Record what changed in the task notes.", func(ctx context.Context, in planUnblockTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if plan.Status != session.PlanActive {
				return fmt.Errorf("cannot change task state while the plan is %s", plan.Status)
			}
			task := findPlanTask(plan, in.TaskID)
			if task == nil {
				return fmt.Errorf("unknown task %q", in.TaskID)
			}
			if task.Status != session.TaskBlocked {
				return fmt.Errorf("task %q is not blocked", in.TaskID)
			}
			task.Status = session.TaskPending
			if note := strings.TrimSpace(in.Notes); note != "" {
				task.Notes = note
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_record_decision", "Persist a non-material implementation decision or execution note. Do not use this to change an approved architectural recommendation or task scope; material changes require a user-approved plan amendment.", func(ctx context.Context, in planDecisionInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		if strings.TrimSpace(in.Decision) == "" || strings.TrimSpace(in.Rationale) == "" {
			return session.Plan{}, fmt.Errorf("decision and rationale are required")
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if err := ensurePlanMutable(plan); err != nil {
				return err
			}
			for _, taskID := range in.AffectedTaskIDs {
				if findPlanTask(plan, taskID) == nil {
					return fmt.Errorf("decision references unknown task %q", taskID)
				}
			}
			decisionID := fmt.Sprintf("decision-%03d", len(plan.Decisions)+1)
			plan.Decisions = append(plan.Decisions, session.PlanDecision{
				ID: decisionID, Decision: strings.TrimSpace(in.Decision), Rationale: strings.TrimSpace(in.Rationale),
				AffectedTaskIDs: in.AffectedTaskIDs, CreatedAt: time.Now().UTC(),
			})
			return nil
		})
	}); err != nil {
		return err
	}
	return nil
}

func ensurePlanMutable(plan *session.Plan) error {
	if plan.Status != session.PlanActive {
		return fmt.Errorf("implementation plan is %s; task and plan mutations require an approved active plan", plan.Status)
	}
	return nil
}

func sessionID(ctx context.Context) (string, error) {
	id, ok := session.IDFromContext(ctx)
	if !ok {
		return "", fmt.Errorf("plan tools require an active Coder session context")
	}
	return id, nil
}

func findPlanTask(plan *session.Plan, taskID string) *session.PlanTask {
	for i := range plan.Tasks {
		if plan.Tasks[i].ID == taskID {
			return &plan.Tasks[i]
		}
	}
	return nil
}
