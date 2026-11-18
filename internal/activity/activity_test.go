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
