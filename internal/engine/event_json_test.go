package engine

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestNarrationEventUsesTheDedicatedWireChannel(t *testing.T) {
	event := Event{
		EventID:     "op_1:8",
		Sequence:    8,
		OperationID: "op_1",
		SessionID:   "0123456789abcdef01234567",
		Type:        EventNarrationDelta,
		OccurredAt:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		Text: &TextDelta{
			Channel: TextChannelNarration,
			Text:    "Inspecting the workspace.",
		},
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	wire := string(encoded)
	for _, field := range []string{
		"\"type\":\"narration.delta\"",
		"\"channel\":\"narration\"",
		"\"text\":\"Inspecting the workspace.\"",
	} {
		if !strings.Contains(wire, field) {
			t.Errorf("narration event JSON missing %s: %s", field, wire)
		}
	}
}

func TestEventDTOUsesStableSnakeCaseWireFields(t *testing.T) {
	event := Event{
		EventID:     "op_1:7",
		Sequence:    7,
		OperationID: "op_1",
		SessionID:   "0123456789abcdef01234567",
		Type:        EventToolActivity,
		OccurredAt:  time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
		Tool: &ToolActivity{
			CallID:      "call-1",
			Name:        "run_command",
			Attempt:     2,
			State:       ToolActivityExecutionFinished,
			Output:      "completed",
			OutputBytes: 9,
			Succeeded:   true,
		},
		Operation: &OperationEventSnapshot{
			EventCursor: 7,
			ID:          "op_1",
			SessionID:   "0123456789abcdef01234567",
			State:       OperationStateSucceeded,
		},
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	text := string(encoded)
	for _, field := range []string{
		"\"event_id\"",
		"\"operation_id\"",
		"\"session_id\"",
		"\"occurred_at\"",
		"\"tool\"",
		"\"call_id\"",
		"\"output_bytes\"",
		"\"execution_finished\"",
		"\"event_cursor\"",
		"\"session_id\"",
	} {
		if !strings.Contains(text, field) {
			t.Errorf("event JSON missing %s: %s", field, text)
		}
	}
	for _, field := range []string{"\"EventID\"", "\"OperationID\"", "\"CallID\""} {
		if strings.Contains(text, field) {
			t.Errorf("event JSON contains unstable exported Go field %s: %s", field, text)
		}
	}
}
