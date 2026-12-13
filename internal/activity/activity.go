// Package activity transports tool lifecycle events to user-interface consumers.
// Activity events are presentation telemetry and are deliberately separate
// from Agentic conversation messages and persisted LLM history.
package activity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type EventType string

const (
	EventStarted                 EventType = "started"
	EventOutput                  EventType = "output"
	EventExecutionFinished       EventType = "execution_finished"
	EventCompleted               EventType = "completed"
	EventFailed                  EventType = "failed"
	EventSuspended               EventType = "suspended"
	EventTerminalHandoffProposed EventType = "terminal_handoff_proposed"
	EventGap                     EventType = "event_gap"
)

const maxPayloadRunes = 6000

// Event describes a tool handler lifecycle transition. CallID correlates the
// event with the model-emitted tool call without adding it to chat history.
// TerminalHandoffProposal is a structured, non-executing request for the host
// to let the user review a command before placing it in an interactive PTY.
type TerminalHandoffProposal struct {
	CallID           string
	Command          string
	WorkingDirectory string
	At               time.Time
}

type Event struct {
	Type      EventType
	SessionID string
	CallID    string
	Name      string
	Attempt   int
	Arguments string
	Result    string
	Output    string
	Handoff   *TerminalHandoffProposal
	Error     string
	Succeeded bool
	At        time.Time
}

// Broker is a buffered, single-consumer event stream shared by tool handlers
// and the TUI. The buffer prevents normal UI render latency from stalling tools.
const (
	defaultSubscriberBuffer = 256
	maxSubscriberBuffer     = 4096
)

// Broker preserves the legacy TUI event channel and offers bounded,
// session-scoped observer subscriptions for independent engine consumers.
type Broker struct {
	events chan Event

	mu          sync.Mutex
	nextSubID   uint64
	subscribers map[uint64]activitySubscriber
}

type activitySubscriber struct {
	sessionID string
	events    chan Event
}

func NewBroker() *Broker {
	return &Broker{
		events:      make(chan Event, 256),
		subscribers: make(map[uint64]activitySubscriber),
	}
}

// Subscribe adds an independent, bounded observer without competing with the
// legacy Events consumer. A slow observer receives one EventGap marker and is
// closed; publishing never waits for observer consumption.
func (b *Broker) Subscribe(sessionID string, bufferSize int) (<-chan Event, func(), error) {
	if b == nil {
		return nil, nil, fmt.Errorf("activity broker is nil")
	}
	if !validSessionID(sessionID) {
		return nil, nil, fmt.Errorf("valid session ID is required")
	}
	if bufferSize <= 0 {
		bufferSize = defaultSubscriberBuffer
	}
	if bufferSize > maxSubscriberBuffer {
		return nil, nil, fmt.Errorf("activity subscriber buffer must not exceed %d", maxSubscriberBuffer)
	}

	ch := make(chan Event, bufferSize)
	b.mu.Lock()
	b.nextSubID++
	id := b.nextSubID
	b.subscribers[id] = activitySubscriber{sessionID: sessionID, events: ch}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if sub, ok := b.subscribers[id]; ok {
				delete(b.subscribers, id)
				close(sub.events)
			}
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe, nil
}

func validSessionID(value string) bool {
	if len(value) != 24 {
		return false
	}
	for _, character := range value {
		if !((character >= '0' && character <= '9') ||
			(character >= 'a' && character <= 'f') ||
			(character >= 'A' && character <= 'F')) {
			return false
		}
	}
	return true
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

	b.mu.Lock()
	for id, subscriber := range b.subscribers {
		if subscriber.sessionID != event.SessionID {
			continue
		}
		select {
		case subscriber.events <- event:
		default:
			for {
				select {
				case <-subscriber.events:
				default:
					goto subscriberDrained
				}
			}
		subscriberDrained:
			gap := Event{Type: EventGap, SessionID: subscriber.sessionID, At: time.Now().UTC()}
			subscriber.events <- gap
			close(subscriber.events)
			delete(b.subscribers, id)
		}
	}
	b.mu.Unlock()

	select {
	case <-ctx.Done():
		return
	default:
	}

	// Preserve a bounded, non-blocking legacy stream for the TUI. If it falls
	// behind, discard stale presentation events and leave an explicit gap marker
	// plus the newest event. Engine observers have their own session-scoped queue.
	select {
	case b.events <- event:
	default:
		for {
			select {
			case <-b.events:
			default:
				goto primaryDrained
			}
		}
	primaryDrained:
		b.events <- Event{Type: EventGap, SessionID: event.SessionID, At: time.Now().UTC()}
		select {
		case b.events <- event:
		default:
		}
	}
}

var (
	bearerPattern     = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]+`)
	jsonSecretPattern = regexp.MustCompile(`(?i)("(?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|secret|authorization|credential|private[_-]?key)"\s*:\s*")((?:\\.|[^"\\])*)(")`)
	secretPattern     = regexp.MustCompile(`(?i)((?:api[_-]?key|access[_-]?token|refresh[_-]?token|password|secret|authorization)\s*[:=]\s*)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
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

// FormatOutputPreview redacts and bounds one transient output chunk. The
// original byte count is returned so a host can distinguish an exact preview
// from a truncated one without receiving unbounded tool output.
func FormatOutputPreview(value string, maxBytes int) (preview string, originalBytes int, truncated bool) {
	safe := redactOutput(value)
	originalBytes = len(safe)
	if maxBytes <= 0 || len(safe) <= maxBytes {
		return safe, originalBytes, false
	}
	const marker = "… [truncated]"
	if maxBytes <= len(marker) {
		end := maxBytes
		for end > 0 && !utf8.ValidString(marker[:end]) {
			end--
		}
		return marker[:end], originalBytes, true
	}
	end := maxBytes - len(marker)
	for end > 0 && !utf8.ValidString(safe[:end]) {
		end--
	}
	return safe[:end] + marker, originalBytes, true
}

// redactOutput handles structured JSON before falling back to the common text
// redactor. This catches sensitive keys whose values are quoted as JSON strings,
// which the text assignment patterns intentionally do not interpret.
func redactOutput(value string) string {
	var decoded any
	if err := json.Unmarshal([]byte(value), &decoded); err == nil {
		switch decoded.(type) {
		case map[string]any, []any:
			redactValue(decoded)
			if encoded, marshalErr := json.Marshal(decoded); marshalErr == nil {
				return string(encoded)
			}
		}
	}
	return redactText(value)
}

// FormatText redacts common credential patterns and bounds raw activity text.
// Use this for errors that are not already serialized through FormatPayload.
func FormatText(value string) string {
	return truncate(redactText(strings.TrimSpace(value)))
}

func redactText(value string) string {
	value = jsonSecretPattern.ReplaceAllString(value, "$1[REDACTED]$3")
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
