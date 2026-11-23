package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/ubpat16/coder/internal/session"
)

func newPlanPanelModel(t *testing.T) (*Model, *session.Store, string, <-chan session.PlanEvent) {
	t.Helper()
	store, err := session.NewStore(t.TempDir(), "/workspace/plan-panel")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreatePlan(sessionID, session.Plan{
		Title: "Build the plan panel", Objective: "Show durable progress while the agent works",
		Tasks: []session.PlanTask{
			{ID: "task-001", Title: "Add plan event subscriptions"},
			{ID: "task-002", Title: "Render the split pane", DependsOn: []string{"task-001"}},
			{ID: "task-003", Title: "Add responsive navigation"},
			{ID: "task-004", Title: "Test live updates"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := store.SubscribePlanEvents()
	t.Cleanup(unsubscribe)
	m := New(Options{Workspace: "/workspace/plan-panel", Sessions: store, SessionID: sessionID, PlanEvents: events})
	return m, store, sessionID, events
}

func TestPlanPanelDefaultsToSplitPaneOnWideTerminal(t *testing.T) {
	m, _, _, _ := newPlanPanelModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	if !m.planOpen || !m.planVisibleInSplit() {
		t.Fatalf("active plan should open in split layout: open=%t split=%t", m.planOpen, m.planVisibleInSplit())
	}
	view := m.View().Content
	if !strings.Contains(view, "Build the plan panel") || !strings.Contains(view, "task-001") {
		t.Fatalf("split view does not contain plan content:\n%s", view)
	}
	if got := len(strings.Split(view, "\n")); got > 36 {
		t.Fatalf("split view has %d rows, want at most terminal height 36", got)
	}
	if got := lipgloss.Width(view); got > 120 {
		t.Fatalf("split view has width %d, want at most terminal width 120", got)
	}
}

func TestPlanPanelCanBeHiddenAndFocusedOnWideTerminal(t *testing.T) {
	m, _, _, _ := newPlanPanelModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})

	if !m.handlePlanKey("ctrl+p") || m.planOpen {
		t.Fatal("Ctrl+P should hide the wide plan pane")
	}
	if !m.handlePlanKey("ctrl+p") || !m.planOpen {
		t.Fatal("Ctrl+P should show the wide plan pane")
	}
	if !m.handlePlanKey("tab") || !m.planFocus {
		t.Fatal("Tab should focus the plan pane")
	}
	if !m.handlePlanKey("down") || m.planCursor != 1 {
		t.Fatalf("down should select the next task; cursor=%d", m.planCursor)
	}
	if !m.handlePlanKey("enter") || !m.planDetails {
		t.Fatal("Enter should expand selected task details")
	}
	if !m.handlePlanKey("esc") || m.planFocus {
		t.Fatal("Escape should return focus to the conversation")
	}
}

func TestPlanPanelUsesDedicatedViewOnNarrowTerminal(t *testing.T) {
	m, _, _, _ := newPlanPanelModel(t)
	m.Update(tea.WindowSizeMsg{Width: 82, Height: 28})
	if !m.planNarrowMode() || m.planFocus {
		t.Fatalf("narrow layout defaults should show summary, not focus view: narrow=%t focus=%t", m.planNarrowMode(), m.planFocus)
	}
	if !strings.Contains(m.View().Content, "Ctrl+P view") {
		t.Fatal("narrow layout should expose the compact plan summary")
	}
	if !m.handlePlanKey("ctrl+p") || !m.planFocus {
		t.Fatal("Ctrl+P should open the dedicated plan view on narrow terminals")
	}
	if !strings.Contains(m.View().Content, "IMPLEMENTATION PLAN") || !strings.Contains(m.View().Content, "task-001") {
		t.Fatalf("dedicated plan view is missing task information:\n%s", m.View().Content)
	}
	if !m.handlePlanKey("esc") || m.planFocus {
		t.Fatal("Escape should return to conversation view")
	}
}

func TestPlanPanelRefreshesFromDurablePlanEvents(t *testing.T) {
	m, store, sessionID, events := newPlanPanelModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.planDetails = true
	updated, err := store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Tasks[0].Notes = "Event-driven progress arrived"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		m.Update(planEventMsg{event: event, ok: true})
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for durable plan event")
	}
	if m.plan == nil || m.plan.Revision != updated.Revision {
		t.Fatalf("TUI plan revision = %v, want %d", m.plan, updated.Revision)
	}
	if !strings.Contains(m.planViewport.GetContent(), "Event-driven progress arrived") {
		t.Fatal("plan panel did not refresh the task's latest progress notes")
	}
}

func TestPlanPanelKeepsSelectedTaskAcrossPlanRevision(t *testing.T) {
	m, store, sessionID, events := newPlanPanelModel(t)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m.movePlanCursor(1)
	if got := m.planSelectedTaskID; got != "task-002" {
		t.Fatalf("selected task = %q, want task-002", got)
	}

	updated, err := store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Tasks = append([]session.PlanTask{{ID: "task-000", Title: "New prerequisite", Status: session.TaskPending}}, plan.Tasks...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-events:
		m.Update(planEventMsg{event: event, ok: true})
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for plan revision event")
	}
	if m.plan.Revision != updated.Revision {
		t.Fatalf("plan revision = %d, want %d", m.plan.Revision, updated.Revision)
	}
	if m.planSelectedTaskID != "task-002" || m.planCursor != 2 {
		t.Fatalf("selected task moved after insertion: id=%q cursor=%d, want task-002 at index 2", m.planSelectedTaskID, m.planCursor)
	}
}
