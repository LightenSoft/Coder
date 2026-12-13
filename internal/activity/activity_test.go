package activity

import (
	"context"
	"strings"
	"testing"
)

func TestBrokerPublishesToolLifecycleEvents(t *testing.T) {
	broker := NewBroker()
	want := Event{Type: EventStarted, CallID: "call-1", Name: "read_file", Arguments: `{"path":"main.go"}`}

	broker.Publish(context.Background(), want)
	got := <-broker.Events()
	if got.Type != want.Type || got.CallID != want.CallID || got.Name != want.Name || got.Arguments != want.Arguments {
		t.Fatalf("published event = %#v, want %#v", got, want)
	}
}

func TestFormatPayloadRedactsSensitiveFields(t *testing.T) {
	got := FormatPayload(map[string]any{
		"path":      "configs/app.toml",
		"api_key":   "secret-api-key",
		"nested":    map[string]any{"refresh_token": "refresh-secret"},
		"header":    "Bearer bearer-secret",
		"password":  "plain-password",
		"safe_text": "ordinary text",
	})

	for _, secret := range []string{"secret-api-key", "refresh-secret", "bearer-secret", "plain-password"} {
		if strings.Contains(got, secret) {
			t.Errorf("formatted payload leaked %q: %s", secret, got)
		}
	}
	for _, expected := range []string{"[REDACTED]", "configs/app.toml", "ordinary text"} {
		if !strings.Contains(got, expected) {
			t.Errorf("formatted payload missing %q: %s", expected, got)
		}
	}
}

func TestFormatOutputRedactsQuotedAssignmentSecretValues(t *testing.T) {
	got := FormatOutput("password=\"a secret with spaces\" safe=visible")
	if strings.Contains(got, "a secret with spaces") || !strings.Contains(got, "[REDACTED]") || !strings.Contains(got, "safe=visible") {
		t.Fatalf("formatted output = %q; expected quoted assignment secret to be redacted", got)
	}
}

func TestFormatOutputRedactsQuotedJSONSecretValues(t *testing.T) {
	input := "{\"password\": \"a secret with spaces\", \"safe\": \"visible\"}\n"
	got := FormatOutput(input)
	if strings.Contains(got, "a secret with spaces") || !strings.Contains(got, "[REDACTED]") || !strings.Contains(got, "visible") {
		t.Fatalf("formatted output = %q; expected quoted JSON secret to be redacted", got)
	}
}

func TestFormatTextRedactsAndBoundsErrorDetails(t *testing.T) {
	got := FormatText("request failed: Authorization=super-secret")
	if strings.Contains(got, "super-secret") || !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("formatted error was not redacted: %q", got)
	}

	long := strings.Repeat("x", maxPayloadRunes+100)
	if got := FormatText(long); len([]rune(got)) > maxPayloadRunes+20 {
		t.Fatalf("formatted error was not bounded: %d runes", len([]rune(got)))
	}
}

func TestBrokerObserversAreSessionScopedAndDoNotCompeteWithLegacyConsumer(t *testing.T) {
	broker := NewBroker()
	sessionA := "0123456789abcdef01234567"
	sessionB := "fedcba9876543210fedcba98"

	observed, unsubscribe, err := broker.Subscribe(sessionA, 8)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	broker.Publish(context.Background(), Event{Type: EventStarted, SessionID: sessionB, CallID: "other"})
	broker.Publish(context.Background(), Event{Type: EventStarted, SessionID: sessionA, CallID: "target"})

	select {
	case event := <-observed:
		if event.SessionID != sessionA || event.CallID != "target" {
			t.Fatalf("observer received unrelated event: %#v", event)
		}
	default:
		t.Fatal("session-scoped observer did not receive its event")
	}

	legacy := <-broker.Events()
	if legacy.CallID != "other" {
		t.Fatalf("legacy event channel = %#v, want first published event", legacy)
	}
}

func TestBrokerSlowObserverReceivesGapAndClosesWithoutBlockingPublish(t *testing.T) {
	broker := NewBroker()
	sessionID := "0123456789abcdef01234567"
	observed, _, err := broker.Subscribe(sessionID, 1)
	if err != nil {
		t.Fatal(err)
	}

	broker.Publish(context.Background(), Event{Type: EventStarted, SessionID: sessionID, CallID: "one"})
	broker.Publish(context.Background(), Event{Type: EventOutput, SessionID: sessionID, CallID: "one", Output: "second"})

	gap, ok := <-observed
	if !ok || gap.Type != EventGap || gap.SessionID != sessionID {
		t.Fatalf("observer gap event = %#v, ok=%v", gap, ok)
	}
	if _, ok := <-observed; ok {
		t.Fatal("slow observer channel should close after the gap marker")
	}
}

func TestBrokerPrimaryQueueRemainsBoundedWhenNoConsumerIsAttached(t *testing.T) {
	broker := NewBroker()
	sessionID := "0123456789abcdef01234567"
	for index := 0; index < 1000; index++ {
		broker.Publish(context.Background(), Event{
			Type: EventOutput, SessionID: sessionID, CallID: "call",
			Output: strings.Repeat("x", 1024),
		})
	}
	if len(broker.events) > cap(broker.events) {
		t.Fatalf("primary queue length %d exceeds capacity %d", len(broker.events), cap(broker.events))
	}
	foundGap := false
	for len(broker.events) > 0 {
		if (<-broker.events).Type == EventGap {
			foundGap = true
		}
	}
	if !foundGap {
		t.Fatal("overflow should leave an explicit gap marker in the legacy stream")
	}
}

func TestFormatOutputPreviewRedactsAndBoundsUTF8Output(t *testing.T) {
	input := "password=must-not-leak " + strings.Repeat("界", 64)
	got, originalBytes, truncated := FormatOutputPreview(input, 48)
	if !truncated || originalBytes <= 48 {
		t.Fatalf("preview metadata = bytes:%d truncated:%v", originalBytes, truncated)
	}
	if len(got) > 48 {
		t.Fatalf("preview length = %d, want bounded output", len(got))
	}
	if strings.Contains(got, "must-not-leak") {
		t.Fatalf("preview leaked a secret: %q", got)
	}
	if !strings.HasSuffix(got, "[truncated]") {
		t.Fatalf("preview missing truncation marker: %q", got)
	}
}

func TestFormatOutputPreviewRedactsSensitiveJSONValues(t *testing.T) {
	input := `{"password":"json-secret","nested":{"access_token":"access-secret"},"visible":"safe"}`
	got, _, truncated := FormatOutputPreview(input, 1024)
	if truncated {
		t.Fatal("small JSON preview should not be truncated")
	}
	for _, secret := range []string{"json-secret", "access-secret"} {
		if strings.Contains(got, secret) {
			t.Errorf("structured output leaked %q: %s", secret, got)
		}
	}
	for _, expected := range []string{"[REDACTED]", "safe"} {
		if !strings.Contains(got, expected) {
			t.Errorf("structured output missing %q: %s", expected, got)
		}
	}
}
