package session

// PlanEvent is a lightweight notification that a durable plan revision was
// committed. Consumers should reload the plan from Store instead of treating
// events as a second source of truth.
type PlanEvent struct {
	SessionID        string
	Revision         int
	Status           PlanStatus
	WorkflowRevision int
	WorkflowStage    PlanningStage
}

// SubscribePlanEvents registers a buffered subscription. If several updates
// arrive before a consumer catches up, the channel retains the newest event;
// the plan itself is durable and can always be reloaded by revision.
func (s *Store) SubscribePlanEvents() (<-chan PlanEvent, func()) {
	ch := make(chan PlanEvent, 1)
	s.planEventMu.Lock()
	if s.planSubs == nil {
		s.planSubs = make(map[uint64]chan PlanEvent)
	}
	s.nextPlanSub++
	subID := s.nextPlanSub
	s.planSubs[subID] = ch
	s.planEventMu.Unlock()

	unsubscribe := func() {
		s.planEventMu.Lock()
		defer s.planEventMu.Unlock()
		if existing, ok := s.planSubs[subID]; ok {
			delete(s.planSubs, subID)
			close(existing)
		}
	}
	return ch, unsubscribe
}

func (s *Store) publishPlanEvent(sessionID string, plan Plan) {
	event := PlanEvent{SessionID: sessionID, Revision: plan.Revision, Status: plan.Status}
	s.planEventMu.Lock()
	defer s.planEventMu.Unlock()
	for _, subscriber := range s.planSubs {
		select {
		case subscriber <- event:
		default:
			// Replace a stale event with the latest committed revision.
			select {
			case <-subscriber:
			default:
			}
			select {
			case subscriber <- event:
			default:
			}
		}
	}
}

func (s *Store) publishPlanningEvent(sessionID string, workflow PlanningWorkflow) {
	event := PlanEvent{
		SessionID:        sessionID,
		WorkflowRevision: workflow.Revision,
		WorkflowStage:    workflow.Stage,
	}
	s.planEventMu.Lock()
	defer s.planEventMu.Unlock()
	for _, subscriber := range s.planSubs {
		select {
		case subscriber <- event:
		default:
			select {
			case <-subscriber:
			default:
			}
			select {
			case subscriber <- event:
			default:
			}
		}
	}
}
