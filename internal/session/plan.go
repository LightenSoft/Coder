package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const planVersion = 1

var ErrPlanNotFound = errors.New("implementation plan not found")

type PlanStatus string

const (
	PlanActive           PlanStatus = "active"
	PlanPaused           PlanStatus = "paused"
	PlanCompleted        PlanStatus = "completed"
	PlanCancelled        PlanStatus = "cancelled"
	PlanAwaitingApproval PlanStatus = "awaiting_approval"
	PlanRejected         PlanStatus = "rejected"
)

type TaskStatus string

const (
	TaskPending    TaskStatus = "pending"
	TaskInProgress TaskStatus = "in_progress"
	TaskBlocked    TaskStatus = "blocked"
	TaskCompleted  TaskStatus = "completed"
)

type Plan struct {
	Version   int            `json:"version"`
	ID        string         `json:"id"`
	Revision  int            `json:"revision"`
	Title     string         `json:"title"`
	Objective string         `json:"objective"`
	Status    PlanStatus     `json:"status"`
	Tasks     []PlanTask     `json:"tasks"`
	Decisions []PlanDecision `json:"decisions,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type PlanTask struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Description        string     `json:"description,omitempty"`
	AcceptanceCriteria []string   `json:"acceptance_criteria,omitempty"`
	DependsOn          []string   `json:"depends_on,omitempty"`
	Status             TaskStatus `json:"status"`
	Notes              string     `json:"notes,omitempty"`
	Verification       string     `json:"verification,omitempty"`
	AffectedFiles      []string   `json:"affected_files,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	StartedAt          *time.Time `json:"started_at,omitempty"`
	CompletedAt        *time.Time `json:"completed_at,omitempty"`
}

type PlanDecision struct {
	ID              string    `json:"id"`
	Decision        string    `json:"decision"`
	Rationale       string    `json:"rationale"`
	AffectedTaskIDs []string  `json:"affected_task_ids,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// LoadPlan returns the current durable implementation plan for a session.
func (s *Store) LoadPlan(sessionID string) (*Plan, error) {
	if !validID(sessionID) {
		return nil, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadPlanLocked(sessionID)
}

// CreatePlan persists the first active plan for a session. A completed or
// cancelled plan is archived before a new plan becomes current.
func (s *Store) CreatePlan(sessionID string, plan Plan) (Plan, error) {
	if !validID(sessionID) {
		return Plan{}, fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	current, err := s.loadPlanLocked(sessionID)
	if err != nil && !errors.Is(err, ErrPlanNotFound) {
		return Plan{}, err
	}
	if current != nil && current.Status != PlanCompleted && current.Status != PlanCancelled && current.Status != PlanRejected {
		return Plan{}, fmt.Errorf("session already has an implementation plan (%s, revision %d); update or complete it before creating another", current.Status, current.Revision)
	}
	if current != nil {
		previous, readErr := os.ReadFile(s.planPath(sessionID))
		if readErr != nil {
			return Plan{}, fmt.Errorf("read previous implementation plan for archival: %w", readErr)
		}
		archivePath := filepath.Join(s.dir, sessionID+".plan."+current.ID+".json")
		if err := atomicWrite(archivePath, previous, 0o600); err != nil {
			return Plan{}, fmt.Errorf("archive previous implementation plan: %w", err)
		}
	}

	id, err := newID()
	if err != nil {
		return Plan{}, err
	}
	now := time.Now().UTC()
	plan.Version = planVersion
	plan.ID = "plan-" + id
	plan.Title = strings.TrimSpace(plan.Title)
	plan.Objective = strings.TrimSpace(plan.Objective)
	plan.Revision = 1
	plan.Status = PlanActive
	workflowForApproval, workflowErr := s.loadPlanningLocked(sessionID)
	if workflowErr != nil && !errors.Is(workflowErr, ErrPlanningNotFound) {
		return Plan{}, workflowErr
	}
	if workflowForApproval != nil {
		if workflowForApproval.Stage != PlanningReadyForPlan {
			return Plan{}, fmt.Errorf("final plan can only be created after recommendations are finalized (stage: %s)", workflowForApproval.Stage)
		}
		plan.Status = PlanAwaitingApproval
		for _, recommendation := range workflowForApproval.Recommendations {
			if recommendation.Status != RecommendationAccepted {
				continue
			}
			decisionID := fmt.Sprintf("approved-%s", strings.TrimPrefix(recommendation.ID, "rec-"))
			plan.Decisions = append(plan.Decisions, PlanDecision{
				ID:        decisionID,
				Decision:  recommendation.Title + ": " + recommendation.Proposal,
				Rationale: recommendation.Rationale,
			})
		}
	}
	plan.CreatedAt = now
	plan.UpdatedAt = now
	usedTaskIDs := make(map[string]struct{}, len(plan.Tasks))
	for i := range plan.Tasks {
		plan.Tasks[i].ID = strings.TrimSpace(plan.Tasks[i].ID)
		if plan.Tasks[i].ID != "" {
			usedTaskIDs[plan.Tasks[i].ID] = struct{}{}
		}
	}
	nextGeneratedID := 1
	for i := range plan.Tasks {
		if plan.Tasks[i].ID == "" {
			for {
				candidate := fmt.Sprintf("task-%03d", nextGeneratedID)
				nextGeneratedID++
				if _, exists := usedTaskIDs[candidate]; !exists {
					plan.Tasks[i].ID = candidate
					usedTaskIDs[candidate] = struct{}{}
					break
				}
			}
		}
		plan.Tasks[i].Status = TaskPending
		plan.Tasks[i].CreatedAt = now
		plan.Tasks[i].StartedAt = nil
		plan.Tasks[i].CompletedAt = nil
	}
	if len(plan.Decisions) > 256 {
		return Plan{}, fmt.Errorf("final plan contains more than 256 decisions; consolidate recommendations")
	}
	if err := validatePlan(&plan); err != nil {
		return Plan{}, err
	}
	if err := s.writePlanLocked(sessionID, plan); err != nil {
		return Plan{}, err
	}
	// Notify consumers immediately after the plan file is durable. If the
	// workflow-stage write below fails, LoadPlanningWorkflow can reconcile the
	// draft to its approval state and wake the model's approval gate.
	s.publishPlanEvent(sessionID, plan)
	if workflowForApproval != nil {
		workflowForApproval.Stage = PlanningAwaitingPlanApproval
		workflowForApproval.FinalPlanID = plan.ID
		workflowForApproval.Revision++
		workflowForApproval.UpdatedAt = now
		if err := s.writePlanningLocked(sessionID, *workflowForApproval); err != nil {
			return Plan{}, err
		}
		s.publishPlanningEvent(sessionID, *workflowForApproval)
	}
	return clonePlan(plan)
}

// UpdatePlan applies a validated mutation and atomically persists the next
// revision. The callback executes while the store lock is held; it must not
// call back into Store methods.
func (s *Store) UpdatePlan(sessionID string, mutate func(*Plan) error) (Plan, error) {
	if !validID(sessionID) {
		return Plan{}, fmt.Errorf("invalid session id")
	}
	if mutate == nil {
		return Plan{}, fmt.Errorf("plan mutation is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	plan, err := s.loadPlanLocked(sessionID)
	if err != nil {
		return Plan{}, err
	}
	if plan.Status == PlanAwaitingApproval || plan.Status == PlanRejected {
		return Plan{}, fmt.Errorf("implementation plan cannot be modified while it is %s", plan.Status)
	}
	if err := mutate(plan); err != nil {
		return Plan{}, err
	}
	plan.Revision++
	plan.UpdatedAt = time.Now().UTC()
	if err := validatePlan(plan); err != nil {
		return Plan{}, err
	}
	if err := s.writePlanLocked(sessionID, *plan); err != nil {
		return Plan{}, err
	}
	s.publishPlanEvent(sessionID, *plan)
	return clonePlan(*plan)
}

func (s *Store) SetPlanStatus(sessionID string, status PlanStatus) (Plan, error) {
	if status != PlanActive && status != PlanPaused && status != PlanCancelled {
		return Plan{}, fmt.Errorf("plan status must be active, paused, or cancelled")
	}
	return s.UpdatePlan(sessionID, func(plan *Plan) error {
		switch status {
		case PlanActive:
			if plan.Status != PlanPaused {
				return fmt.Errorf("only a paused plan can be resumed; current status is %s", plan.Status)
			}
		case PlanPaused:
			if plan.Status != PlanActive {
				return fmt.Errorf("only an active plan can be paused; current status is %s", plan.Status)
			}
		case PlanCancelled:
			if plan.Status == PlanCompleted || plan.Status == PlanCancelled || plan.Status == PlanRejected {
				return fmt.Errorf("cannot cancel a %s plan", plan.Status)
			}
		}
		plan.Status = status
		return nil
	})
}

// ExportPlan writes a Markdown snapshot beside the session's private durable
// state and returns its absolute path.
func (s *Store) ExportPlan(sessionID string) (string, error) {
	plan, err := s.LoadPlan(sessionID)
	if err != nil {
		return "", err
	}
	path := filepath.Join(s.dir, sessionID+".plan.md")
	if err := atomicWrite(path, []byte(PlanMarkdown(*plan)), 0o600); err != nil {
		return "", fmt.Errorf("export implementation plan: %w", err)
	}
	return path, nil
}

func (s *Store) loadPlanLocked(sessionID string) (*Plan, error) {
	data, err := os.ReadFile(s.planPath(sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrPlanNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read implementation plan: %w", err)
	}
	var plan Plan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, fmt.Errorf("decode implementation plan: %w", err)
	}
	if err := validatePlan(&plan); err != nil {
		return nil, fmt.Errorf("validate persisted implementation plan: %w", err)
	}
	return &plan, nil
}

func (s *Store) writePlanLocked(sessionID string, plan Plan) error {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return fmt.Errorf("encode implementation plan: %w", err)
	}
	if err := atomicWrite(s.planPath(sessionID), data, 0o600); err != nil {
		return fmt.Errorf("persist implementation plan: %w", err)
	}
	return nil
}

func (s *Store) planPath(sessionID string) string {
	return filepath.Join(s.dir, sessionID+".plan.json")
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".plan-*.tmp")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if directory, err := os.Open(dir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

func validatePlan(plan *Plan) error {
	if plan.Version != planVersion {
		return fmt.Errorf("unsupported plan version %d", plan.Version)
	}
	plan.ID = strings.TrimSpace(plan.ID)
	plan.Title = strings.TrimSpace(plan.Title)
	plan.Objective = strings.TrimSpace(plan.Objective)
	if !strings.HasPrefix(plan.ID, "plan-") || !validID(strings.TrimPrefix(plan.ID, "plan-")) {
		return fmt.Errorf("plan id must be a generated plan identifier")
	}
	if plan.Title == "" || plan.Objective == "" {
		return fmt.Errorf("plan title and objective are required")
	}
	if plan.Revision < 1 {
		return fmt.Errorf("plan revision must be positive")
	}
	switch plan.Status {
	case PlanActive, PlanPaused, PlanCompleted, PlanCancelled, PlanAwaitingApproval, PlanRejected:
	default:
		return fmt.Errorf("invalid plan status %q", plan.Status)
	}
	if len(plan.Tasks) == 0 {
		return fmt.Errorf("an implementation plan must contain at least one task")
	}
	if len(plan.Tasks) > 256 {
		return fmt.Errorf("an implementation plan cannot contain more than 256 tasks")
	}
	if len(plan.Decisions) > 256 {
		return fmt.Errorf("an implementation plan cannot contain more than 256 decisions")
	}
	indices := make(map[string]int, len(plan.Tasks))
	inProgress := 0
	for index := range plan.Tasks {
		task := &plan.Tasks[index]
		task.ID = strings.TrimSpace(task.ID)
		task.Title = strings.TrimSpace(task.Title)
		for dependencyIndex := range task.DependsOn {
			task.DependsOn[dependencyIndex] = strings.TrimSpace(task.DependsOn[dependencyIndex])
		}
		if !validTaskID(task.ID) || task.Title == "" {
			return fmt.Errorf("task %d requires a valid id and title", index+1)
		}
		if _, exists := indices[task.ID]; exists {
			return fmt.Errorf("duplicate task id %q", task.ID)
		}
		indices[task.ID] = index
		switch task.Status {
		case TaskPending, TaskInProgress, TaskBlocked, TaskCompleted:
		default:
			return fmt.Errorf("task %q has invalid status %q", task.ID, task.Status)
		}
		if task.Status == TaskInProgress {
			inProgress++
		}
		if task.Status == TaskCompleted && strings.TrimSpace(task.Verification) == "" {
			return fmt.Errorf("completed task %q requires verification evidence", task.ID)
		}
	}
	for _, task := range plan.Tasks {
		seen := make(map[string]struct{}, len(task.DependsOn))
		for _, dependency := range task.DependsOn {
			if dependency == task.ID {
				return fmt.Errorf("task %q cannot depend on itself", task.ID)
			}
			if _, exists := indices[dependency]; !exists {
				return fmt.Errorf("task %q depends on unknown task %q", task.ID, dependency)
			}
			if _, exists := seen[dependency]; exists {
				return fmt.Errorf("task %q has duplicate dependency %q", task.ID, dependency)
			}
			seen[dependency] = struct{}{}
		}
	}
	if inProgress > 1 {
		return fmt.Errorf("implementation plan may have only one in-progress task")
	}
	if hasDependencyCycle(plan.Tasks, indices) {
		return fmt.Errorf("implementation plan contains a task dependency cycle")
	}
	for _, task := range plan.Tasks {
		if task.Status != TaskCompleted {
			continue
		}
		for _, dependency := range task.DependsOn {
			if plan.Tasks[indices[dependency]].Status != TaskCompleted {
				return fmt.Errorf("completed task %q has unfinished dependency %q", task.ID, dependency)
			}
		}
	}
	decisionIDs := make(map[string]struct{}, len(plan.Decisions))
	for index := range plan.Decisions {
		decision := &plan.Decisions[index]
		decision.ID = strings.TrimSpace(decision.ID)
		decision.Decision = strings.TrimSpace(decision.Decision)
		decision.Rationale = strings.TrimSpace(decision.Rationale)
		if decision.ID == "" || decision.Decision == "" || decision.Rationale == "" {
			return fmt.Errorf("decision %d requires an id, decision, and rationale", index+1)
		}
		if _, exists := decisionIDs[decision.ID]; exists {
			return fmt.Errorf("duplicate decision id %q", decision.ID)
		}
		decisionIDs[decision.ID] = struct{}{}
		for _, taskID := range decision.AffectedTaskIDs {
			if _, exists := indices[taskID]; !exists {
				return fmt.Errorf("decision %q references unknown task %q", decision.ID, taskID)
			}
		}
	}
	if plan.Status == PlanCompleted {
		for _, task := range plan.Tasks {
			if task.Status != TaskCompleted {
				return fmt.Errorf("completed plan contains unfinished task %q", task.ID)
			}
		}
	}
	return nil
}

func hasDependencyCycle(tasks []PlanTask, indices map[string]int) bool {
	states := make(map[string]uint8, len(tasks))
	var visit func(string) bool
	visit = func(id string) bool {
		if states[id] == 1 {
			return true
		}
		if states[id] == 2 {
			return false
		}
		states[id] = 1
		for _, dependency := range tasks[indices[id]].DependsOn {
			if visit(dependency) {
				return true
			}
		}
		states[id] = 2
		return false
	}
	for _, task := range tasks {
		if visit(task.ID) {
			return true
		}
	}
	return false
}

func validTaskID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func clonePlan(plan Plan) (Plan, error) {
	data, err := json.Marshal(plan)
	if err != nil {
		return Plan{}, err
	}
	var clone Plan
	if err := json.Unmarshal(data, &clone); err != nil {
		return Plan{}, err
	}
	return clone, nil
}

func planTaskDependenciesComplete(plan *Plan, task PlanTask) bool {
	for _, dependencyID := range task.DependsOn {
		completed := false
		for _, dependency := range plan.Tasks {
			if dependency.ID == dependencyID && dependency.Status == TaskCompleted {
				completed = true
				break
			}
		}
		if !completed {
			return false
		}
	}
	return true
}

// PlanMarkdown creates a stable human-readable export.
func PlanMarkdown(plan Plan) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", plan.Title, plan.Objective)
	fmt.Fprintf(&b, "- Status: **%s**\n- Revision: **%d**\n- Plan ID: `%s`\n\n", plan.Status, plan.Revision, plan.ID)
	for _, status := range []TaskStatus{TaskInProgress, TaskBlocked, TaskPending, TaskCompleted} {
		var tasks []PlanTask
		for _, task := range plan.Tasks {
			if task.Status == status {
				tasks = append(tasks, task)
			}
		}
		if len(tasks) == 0 {
			continue
		}
		sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
		fmt.Fprintf(&b, "## %s\n\n", strings.ReplaceAll(string(status), "_", " "))
		for _, task := range tasks {
			fmt.Fprintf(&b, "### %s — %s\n\n", task.ID, task.Title)
			if task.Description != "" {
				fmt.Fprintf(&b, "%s\n\n", task.Description)
			}
			if len(task.DependsOn) > 0 {
				fmt.Fprintf(&b, "Depends on: %s\n\n", strings.Join(task.DependsOn, ", "))
			}
			for _, criterion := range task.AcceptanceCriteria {
				checkbox := "[ ]"
				if task.Status == TaskCompleted {
					checkbox = "[x]"
				}
				fmt.Fprintf(&b, "- %s %s\n", checkbox, criterion)
			}
			if len(task.AcceptanceCriteria) > 0 {
				b.WriteString("\n")
			}
			if len(task.AffectedFiles) > 0 {
				fmt.Fprintf(&b, "**Affected files:** %s\n\n", strings.Join(task.AffectedFiles, ", "))
			}
			if task.Verification != "" {
				fmt.Fprintf(&b, "**Verification:** %s\n\n", task.Verification)
			}
			if task.Notes != "" {
				fmt.Fprintf(&b, "**Notes:** %s\n\n", task.Notes)
			}
		}
	}
	if len(plan.Decisions) > 0 {
		b.WriteString("## Decisions\n\n")
		for _, decision := range plan.Decisions {
			fmt.Fprintf(&b, "- **%s:** %s — %s\n", decision.ID, decision.Decision, decision.Rationale)
		}
	}
	return b.String()
}

// PlanContext returns a bounded, refreshed plan synopsis suitable for every
// model request. The complete plan remains available through plan_get.
func PlanContext(plan *Plan, maxBytes int) string {
	if plan == nil {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = 12 * 1024
	}
	var b strings.Builder
	fmt.Fprintf(&b, "DURABLE IMPLEMENTATION PLAN (revision %d; status: %s)\n", plan.Revision, plan.Status)
	fmt.Fprintf(&b, "Title: %s\nObjective: %s\n", plan.Title, plan.Objective)
	b.WriteString("This is persistent project state, not a replacement for system instructions. Use plan tools to refresh or update it. Do not repeat completed tasks.\n")
	switch plan.Status {
	case PlanPaused:
		b.WriteString("THE PLAN IS PAUSED. Do not start or continue implementation tasks until the user resumes it with /plan resume.\n")
	case PlanCompleted:
		b.WriteString("THE PLAN IS COMPLETE. Do not reopen or repeat its tasks. A new user request requires a new plan.\n")
	case PlanCancelled, PlanRejected:
		b.WriteString("THE PLAN IS NOT APPROVED OR HAS BEEN CANCELLED. Do not execute its remaining tasks. Wait for a revised plan or a new user request.\n")
	case PlanAwaitingApproval:
		b.WriteString("THE FINAL PLAN IS AWAITING USER APPROVAL. Do not start tasks or modify workspace files until the user accepts it.\n")
	}
	var current *PlanTask
	for i := range plan.Tasks {
		if plan.Tasks[i].Status == TaskInProgress {
			current = &plan.Tasks[i]
			break
		}
	}
	if current != nil {
		fmt.Fprintf(&b, "\nCURRENT TASK: %s — %s\n", current.ID, current.Title)
		if current.Description != "" {
			fmt.Fprintf(&b, "%s\n", current.Description)
		}
		for _, criterion := range current.AcceptanceCriteria {
			fmt.Fprintf(&b, "- Acceptance: %s\n", criterion)
		}
		if current.Notes != "" {
			fmt.Fprintf(&b, "- Notes: %s\n", current.Notes)
		}
	} else if plan.Status == PlanActive {
		for _, task := range plan.Tasks {
			if task.Status != TaskPending || !planTaskDependenciesComplete(plan, task) {
				continue
			}
			fmt.Fprintf(&b, "\nNEXT AVAILABLE WORK: %s — %s\n", task.ID, task.Title)
			if task.Description != "" {
				fmt.Fprintf(&b, "%s\n", task.Description)
			}
			for _, criterion := range task.AcceptanceCriteria {
				fmt.Fprintf(&b, "- Acceptance: %s\n", criterion)
			}
			break
		}
	}
	b.WriteString("\nTASK STATUS:\n")
	for _, task := range plan.Tasks {
		fmt.Fprintf(&b, "- %s: %s — %s\n", task.ID, task.Status, task.Title)
	}
	if len(plan.Decisions) > 0 {
		b.WriteString("\nRECENT DECISIONS:\n")
		start := max(0, len(plan.Decisions)-5)
		for _, decision := range plan.Decisions[start:] {
			fmt.Fprintf(&b, "- %s: %s (%s)\n", decision.Decision, decision.Rationale, decision.ID)
		}
	}
	value := b.String()
	const truncatedNotice = "\n[Plan context truncated; call plan_get for full details.]"
	if len(value) > maxBytes {
		cut := max(0, maxBytes-len(truncatedNotice))
		for cut > 0 && !utf8.ValidString(value[:cut]) {
			cut--
		}
		value = value[:cut] + truncatedNotice
	}
	return value
}
