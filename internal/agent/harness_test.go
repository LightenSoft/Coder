package agent

import (
	"encoding/json"
	"strings"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/regularkevvv/agentic/harness"
	"github.com/regularkevvv/agentic/harness/observe"
)

func TestRecoveryDetailsExposeOnlyDurableFrontierMetadata(t *testing.T) {
	snapshot := harness.Snapshot{
		Cursor: 42, State: harness.SessionSuspended, RunID: "run-safe-01",
		Pending: []harness.QueueEntry{{
			ID: "queue-1", Kind: harness.QueueFollowUp,
			Message: agentic.NewTextMessage(agentic.RoleUser, "private pending prompt"),
		}},
		Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "private transcript")},
		Suspension: &agentic.Suspension{
			ID: "suspension-safe-01", Kind: "harness.recovery.indeterminate",
			Payload: []byte("private suspension payload"),
		},
	}
	details := recoveryDetailsFromSnapshot(snapshot)
	if !details.SnapshotAvailable || details.JournalCursor != 42 || details.SessionState != "suspended" ||
		details.RunID != "run-safe-01" || details.PendingInputCount != 1 ||
		details.SuspensionID != "suspension-safe-01" || details.SuspensionKind != "harness.recovery.indeterminate" {
		t.Fatalf("recovery details = %#v", details)
	}
	encoded, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"private pending prompt", "private transcript", "private suspension payload"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("recovery details leaked %q: %s", forbidden, encoded)
		}
	}
	if strings.Contains(string(encoded), "Payload") || strings.Contains(string(encoded), "Messages") {
		t.Fatalf("recovery details included non-metadata fields: %s", encoded)
	}
}

func TestUnknownOutcomeResolutionsNeverApproveOrRetryIndeterminateTools(t *testing.T) {
	payload := json.RawMessage(`{
		"version": 1,
		"calls": [
			{"id": "call-write", "name": "write_file", "state": 3},
			{"id": "call-shell", "name": "run_command", "state": 3}
		]
	}`)

	resolutions, names, err := unknownOutcomeResolutions(payload)
	if err != nil {
		t.Fatalf("build recovery resolutions: %v", err)
	}
	if len(resolutions) != 2 || len(names) != 2 {
		t.Fatalf("got %d resolutions and %d names, want two of each", len(resolutions), len(names))
	}
	for index, resolution := range resolutions {
		if resolution.Action != harness.ResolutionExternalResult {
			t.Errorf("resolution %q action = %v, want external result", resolution.CallID, resolution.Action)
		}
		if resolution.CallID == "" || resolution.Reason == "" {
			t.Errorf("resolution is missing its call ID or reason: %#v", resolution)
		}
		result, ok := resolution.Result.(map[string]any)
		if !ok {
			t.Fatalf("resolution result type = %T, want map[string]any", resolution.Result)
		}
		if result["status"] != "unknown" {
			t.Errorf("resolution status = %v, want unknown", result["status"])
		}
		message, _ := result["message"].(string)
		if !strings.Contains(message, "not executed again") || !strings.Contains(message, "may or may not have happened") {
			t.Errorf("resolution does not communicate the uncertainty and no-retry policy: %q", message)
		}
		if names[index] == "" {
			t.Errorf("tool name %d is empty", index)
		}
	}
}

func TestUnknownOutcomeResolutionsRejectMalformedFrontiers(t *testing.T) {
	cases := map[string]string{
		"unsupported version": `{"version": 2, "calls": [{"id":"call-1","name":"write_file","state":3}]}`,
		"empty calls":         `{"version": 1, "calls": []}`,
		"empty call ID":       `{"version": 1, "calls": [{"id":"","name":"write_file","state":3}]}`,
		"non-indeterminate":   `{"version": 1, "calls": [{"id":"call-1","name":"write_file","state":2}]}`,
		"missing state":       `{"version": 1, "calls": [{"id":"call-1","name":"write_file"}]}`,
		"duplicate call ID":   `{"version": 1, "calls": [{"id":"call-1","name":"write_file","state":3},{"id":"call-1","name":"run_command","state":3}]}`,
	}
	for name, payload := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := unknownOutcomeResolutions(json.RawMessage(payload)); err == nil {
				t.Fatal("expected malformed recovery frontier to be rejected")
			}
		})
	}
}

func TestForwardObservationKeepsFinalAnswerAfterToolNarration(t *testing.T) {
	out := make(chan agentic.StreamEvent, 8)
	previewedText := make(map[int]string)
	seenTools := make(map[string]bool)

	forwardObservation(out, harness.Observation{
		Kind:      "text.delta",
		Turn:      1,
		TextDelta: "I will inspect the relevant files first.",
	}, previewedText, seenTools)
	forwardObservation(out, harness.Observation{
		Kind: "assistant.committed",
		Turn: 1,
		Message: &observe.Message{
			Text:  "I will inspect the relevant files first.",
			Tools: []observe.Tool{{CallID: "call-1", Name: "read_file"}},
		},
	}, previewedText, seenTools)
	forwardObservation(out, harness.Observation{
		Kind:    "assistant.committed",
		Turn:    1,
		Message: &observe.Message{Text: "The fix is implemented and verified."},
	}, previewedText, seenTools)
	close(out)

	var textDeltas []string
	var toolCalls int
	for event := range out {
		switch event.Type {
		case agentic.StreamEventTextDelta:
			textDeltas = append(textDeltas, event.Delta)
		case agentic.StreamEventToolCallStart:
			toolCalls++
		}
	}
	if len(textDeltas) != 2 || textDeltas[0] != "I will inspect the relevant files first." || textDeltas[1] != "The fix is implemented and verified." {
		t.Fatalf("forwarded text deltas = %#v, want narration and final answer", textDeltas)
	}
	if toolCalls != 1 {
		t.Fatalf("forwarded tool starts = %d, want one", toolCalls)
	}
}
