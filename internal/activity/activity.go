// Package activity transports tool lifecycle events to user-interface consumers.
// Activity events are presentation telemetry and are deliberately separate
// from Agentic conversation messages and persisted LLM history.
package activity

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

type EventType string

const (
	EventStarted           EventType = "started"
	EventOutput            EventType = "output"
	EventExecutionFinished EventType = "execution_finished"
	EventCompleted         EventType = "completed"
	EventFailed            EventType = "failed"
	EventSuspended         EventType = "suspended"
)

const maxPayloadRunes = 6000

// Event describes a tool handler lifecycle transition. CallID correlates the
// event with the model-emitted tool call without adding it to chat history.
type Event struct {
	Type      EventType
	CallID    string
	Name      string
	Attempt   int
	Arguments string
	Result    string
	Output    string
	Error     string
	Succeeded bool
	At        time.Time
}

// Broker is a buffered, single-consumer event stream shared by tool handlers
// and the TUI. The buffer prevents normal UI render latency from stalling tools.
type Broker struct {
	events chan Event
}

func NewBroker() *Broker {
	return &Broker{events: make(chan Event, 256)}
}

func (b *Broker) Events() <-chan Event {
	if b == nil {
		return nil
	}
	return b.events
}

// Publish sends an event unless the associated operation has been cancelled.
// Completion/failure events should use context.WithoutCancel so the terminal
// receives the final state even when a tool returns because of cancellation.
func (b *Broker) Publish(ctx context.Context, event Event) {
	if b == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case b.events <- event:
	case <-ctx.Done():
	}
}

var (
	bearerPattern = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	secretPattern = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|secret|authorization)\s*[:=]\s*)[^\s,;]+`)
)

// FormatPayload produces a bounded, pretty JSON preview with common secret
// fields redacted. It is intended for local activity inspection, not auditing.
func FormatPayload(value any) string {
	if value == nil {
		return "{}"
	}
	data, err := json.Marshal(value)
	if err != nil {
		return redactText(strings.TrimSpace(toString(value)))
	}

	var decoded any
	if err := json.Unmarshal(data, &decoded); err == nil {
		redactValue(decoded)
		if pretty, err := json.MarshalIndent(decoded, "", "  "); err == nil {
			return truncate(redactText(string(pretty)))
		}
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, data, "", "  ") == nil {
		return truncate(redactText(pretty.String()))
	}
	return truncate(redactText(string(data)))
}

func redactValue(value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			if isSensitiveKey(key) {
				typed[key] = "[REDACTED]"
				continue
			}
			redactValue(item)
		}
	case []any:
		for _, item := range typed {
			redactValue(item)
		}
	}
}

func isSensitiveKey(key string) bool {
	key = strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", "_"), " ", "_"))
	for _, marker := range []string{"password", "secret", "token", "api_key", "apikey", "authorization", "credential", "private_key"} {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

// FormatOutput redacts common credential patterns without trimming whitespace,
// so terminal output retains its original line structure in the transient UI.
func FormatOutput(value string) string {
	return redactText(value)
}

// FormatText redacts common credential patterns and bounds raw activity text.
// Use this for errors that are not already serialized through FormatPayload.
func FormatText(value string) string {
	return truncate(redactText(strings.TrimSpace(value)))
}

func redactText(value string) string {
	value = bearerPattern.ReplaceAllString(value, "$1[REDACTED]")
	return secretPattern.ReplaceAllString(value, "$1[REDACTED]")
}

func truncate(value string) string {
	runes := []rune(value)
	if len(runes) <= maxPayloadRunes {
		return value
	}
	return string(runes[:maxPayloadRunes]) + "… [truncated]"
}

func toString(value any) string {
	data, err := json.Marshal(value)
	if err == nil {
		return string(data)
	}
	return "[unavailable]"
}
