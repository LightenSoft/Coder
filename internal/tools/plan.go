package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/session"
)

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
	if err := addAuto(agent, "plan_create", "Create the durable implementation plan for a multi-step task. Create a plan before implementation; include task IDs, dependencies, acceptance criteria, and realistic verification. Only one non-terminal plan may exist per session.", func(ctx context.Context, in planCreateInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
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
	if err := addAuto(agent, "plan_update", "Update the durable plan title or objective when the user changes the goal. Do not silently change the user's intended scope; explain material scope changes first.", func(ctx context.Context, in planUpdateInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if err := ensurePlanMutable(plan); err != nil {
				return err
			}
			if in.Title != nil {
				plan.Title = strings.TrimSpace(*in.Title)
			}
			if in.Objective != nil {
				plan.Objective = strings.TrimSpace(*in.Objective)
			}
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_add_task", "Add a newly discovered implementation task to the durable plan. Use stable IDs and declare dependencies. Explain material scope expansion to the user.", func(ctx context.Context, in planAddTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
		}
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
			if err := ensurePlanMutable(plan); err != nil {
				return err
			}
			taskID := strings.TrimSpace(in.ID)
			if taskID == "" {
				for sequence := 1; ; sequence++ {
					candidate := fmt.Sprintf("task-%03d", sequence)
					if findPlanTask(plan, candidate) == nil {
						taskID = candidate
						break
					}
				}
			}
			plan.Tasks = append(plan.Tasks, session.PlanTask{
				ID: taskID, Title: in.Title, Description: in.Description,
				AcceptanceCriteria: in.AcceptanceCriteria, DependsOn: in.DependsOn,
				Status: session.TaskPending, CreatedAt: time.Now().UTC(),
			})
			return nil
		})
	}); err != nil {
		return err
	}
	if err := addAuto(agent, "plan_update_task", "Update a task's description, title, progress notes, acceptance criteria or dependencies without changing its execution status.", func(ctx context.Context, in planUpdateTaskInput) (session.Plan, error) {
		id, err := sessionID(ctx)
		if err != nil {
			return session.Plan{}, err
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
		return r.plans.UpdatePlan(id, func(plan *session.Plan) error {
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
	if err := addAuto(agent, "plan_record_decision", "Persist an architectural or implementation decision so it remains available after conversation compaction and recovery.", func(ctx context.Context, in planDecisionInput) (session.Plan, error) {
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
	if plan.Status == session.PlanCompleted || plan.Status == session.PlanCancelled {
		return fmt.Errorf("implementation plan is %s and is immutable", plan.Status)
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
