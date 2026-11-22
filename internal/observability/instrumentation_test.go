package observability

import (
	"testing"

	agentic "github.com/regularkevvv/agentic"
)

type recordingModelSpan struct {
	events []agentic.StreamEvent
}

func (s *recordingModelSpan) ObserveStreamEvent(event agentic.StreamEvent) {
	s.events = append(s.events, event)
}

func (*recordingModelSpan) End(agentic.ModelOperationResult) {}

func TestModelSpanForwardsStreamEventsToBothObservers(t *testing.T) {
	telemetry := &recordingModelSpan{}
	presentation := &recordingModelSpan{}
	span := modelSpan{telemetry: telemetry, presentation: presentation}
	event := agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "sample"}

	span.ObserveStreamEvent(event)

	for name, observer := range map[string]*recordingModelSpan{
		"telemetry":    telemetry,
		"presentation": presentation,
	} {
		if len(observer.events) != 1 {
			t.Fatalf("%s observer received %d stream events, want 1", name, len(observer.events))
		}
		if observer.events[0].Type != event.Type || observer.events[0].Delta != event.Delta {
			t.Fatalf("%s observer received %#v, want %#v", name, observer.events[0], event)
		}
	}
}
