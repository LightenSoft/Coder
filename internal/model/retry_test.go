package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"
)

type fakeModel struct {
	responses []*agentic.ChatResponse
	errors    []error
	calls     atomic.Int32
}

func (m *fakeModel) Name() string { return "fake:test" }

func (m *fakeModel) Request(context.Context, *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	index := int(m.calls.Add(1)) - 1
	if index < len(m.errors) && m.errors[index] != nil {
		return nil, m.errors[index]
	}
	if index < len(m.responses) {
		return m.responses[index], nil
	}
	return nil, errors.New("unexpected fake request")
}

type fakeStreamModel struct {
	*fakeModel
	streams []streamAttempt
}

type streamAttempt struct {
	events []agentic.StreamEvent
	err    error
}

func (m *fakeStreamModel) RequestStream(context.Context, *agentic.ChatRequest) (*agentic.StreamResult, error) {
	index := int(m.calls.Add(1)) - 1
	if index >= len(m.streams) {
		return nil, errors.New("unexpected fake stream request")
	}
	attempt := m.streams[index]
	if attempt.err != nil {
		return nil, attempt.err
	}
	ch := make(chan agentic.StreamEvent, len(attempt.events))
	for _, event := range attempt.events {
		ch <- event
	}
	close(ch)
	return agentic.NewStreamResult(ch), nil
}

type blockingModel struct {
	calls atomic.Int32
}

func (m *blockingModel) Name() string { return "fake:blocking" }

func (m *blockingModel) Request(ctx context.Context, _ *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.calls.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

type stalledStreamModel struct {
	calls atomic.Int32
}

func (m *stalledStreamModel) Name() string { return "fake:stalled-stream" }

func (m *stalledStreamModel) Request(context.Context, *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	return nil, errors.New("unexpected non-stream request")
}

func (m *stalledStreamModel) RequestStream(context.Context, *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.calls.Add(1)
	return agentic.NewStreamResult(make(chan agentic.StreamEvent)), nil
}

func TestReliableModelHonorsRequestTimeout(t *testing.T) {
	inner := &blockingModel{}
	model := &reliableModel{inner: inner, requestTimeout: 10 * time.Millisecond}

	_, err := model.Request(context.Background(), &agentic.ChatRequest{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Request() error = %v, want context deadline exceeded", err)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("request calls = %d, want 1 (timeouts must not be retried)", got)
	}
}

func TestReliableStreamingModelHonorsRequestTimeout(t *testing.T) {
	inner := &stalledStreamModel{}
	reliable := &reliableModel{inner: inner, requestTimeout: 10 * time.Millisecond}
	model := &reliableStreamingModel{reliableModel: reliable, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var streamErr error
	for event := range stream.Events {
		if event.Type == agentic.StreamEventError {
			streamErr = event.Error
		}
	}
	if !errors.Is(streamErr, context.DeadlineExceeded) {
		t.Fatalf("stream error = %v, want context deadline exceeded", streamErr)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("stream calls = %d, want 1", got)
	}
}

func TestReliableModelRetriesEmptyResponse(t *testing.T) {
	inner := &fakeModel{
		responses: []*agentic.ChatResponse{
			{Message: agentic.NewTextMessage(agentic.RoleAssistant, " \n\t")},
			{Message: agentic.NewTextMessage(agentic.RoleAssistant, "recovered")},
		},
	}
	model := &reliableModel{inner: inner}

	response, err := model.Request(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	if got := response.Message.GetTextContent(); got != "recovered" {
		t.Fatalf("response text = %q, want recovered", got)
	}
	if got := inner.calls.Load(); got != 2 {
		t.Fatalf("request calls = %d, want 2", got)
	}
}

func TestReliableModelCapsRetriesAtThreeAttempts(t *testing.T) {
	inner := &fakeModel{errors: []error{
		errors.New("provider returned status 503: unavailable"),
		errors.New("provider returned status 503: unavailable"),
		errors.New("provider returned status 503: unavailable"),
		errors.New("provider returned status 503: unavailable"),
	}}
	model := &reliableModel{inner: inner}

	_, err := model.Request(context.Background(), &agentic.ChatRequest{})
	if err == nil || !strings.Contains(err.Error(), "after 3 attempt(s)") {
		t.Fatalf("Request() error = %v, want failure after three attempts", err)
	}
	if got := inner.calls.Load(); got != providerMaxRetries+1 {
		t.Fatalf("request calls = %d, want %d", got, providerMaxRetries+1)
	}
}

func TestReliableModelRetriesAbortedFinishReason(t *testing.T) {
	inner := &fakeModel{
		responses: []*agentic.ChatResponse{
			{
				ID:              "failed-response",
				Message:         agentic.NewTextMessage(agentic.RoleAssistant, "partial output"),
				FinishReason:    agentic.FinishReasonError,
				RawFinishReason: "provider_error",
			},
			{Message: agentic.NewTextMessage(agentic.RoleAssistant, "recovered")},
		},
	}
	model := &reliableModel{inner: inner}

	response, err := model.Request(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	if got := response.Message.GetTextContent(); got != "recovered" {
		t.Fatalf("response text = %q, want recovered", got)
	}
	if got := inner.calls.Load(); got != 2 {
		t.Fatalf("request calls = %d, want 2", got)
	}
}

func TestReliableModelDoesNotRetryPermanentError(t *testing.T) {
	inner := &fakeModel{errors: []error{errors.New("provider returned status 401: unauthorized")}}
	model := &reliableModel{inner: inner}

	_, err := model.Request(context.Background(), &agentic.ChatRequest{})
	if err == nil || !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("Request() error = %v, want unauthorized", err)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("request calls = %d, want 1", got)
	}
}

func TestRetryableProviderErrorDoesNotRetryWrappedEmptyModelError(t *testing.T) {
	err := fmt.Errorf("%w: 400 Bad Request: No models loaded", errEmptyProviderResponse)
	if retryableProviderError(err) {
		t.Fatalf("retryableProviderError(%v) = true, want false", err)
	}
}

func TestReliableStreamingModelRetriesBeforeUsableOutput(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{
			{events: []agentic.StreamEvent{{Type: agentic.StreamEventError, Error: errors.New("empty response from provider")}}},
			{events: []agentic.StreamEvent{
				{Type: agentic.StreamEventTextDelta, Delta: "hello"},
				{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
			}},
		},
	}
	model := &reliableStreamingModel{reliableModel: &reliableModel{inner: inner}, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var text string
	var streamErr error
	for event := range stream.Events {
		if event.Type == agentic.StreamEventTextDelta {
			text += event.Delta
		}
		if event.Type == agentic.StreamEventError {
			streamErr = event.Error
		}
	}
	if streamErr != nil {
		t.Fatalf("stream error = %v", streamErr)
	}
	if text != "hello" {
		t.Fatalf("stream text = %q, want hello", text)
	}
	if got := inner.calls.Load(); got != 2 {
		t.Fatalf("stream calls = %d, want 2", got)
	}
}

func TestReliableStreamingModelRetriesEmptyDoneEvent(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{
			{events: []agentic.StreamEvent{{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop}}},
			{events: []agentic.StreamEvent{
				{Type: agentic.StreamEventTextDelta, Delta: "recovered"},
				{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
			}},
		},
	}
	model := &reliableStreamingModel{reliableModel: &reliableModel{inner: inner}, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var text string
	var doneEvents int
	for event := range stream.Events {
		if event.Type == agentic.StreamEventTextDelta {
			text += event.Delta
		}
		if event.Type == agentic.StreamEventDone {
			doneEvents++
		}
		if event.Type == agentic.StreamEventError {
			t.Fatalf("stream emitted error after retry: %v", event.Error)
		}
	}
	if text != "recovered" {
		t.Fatalf("stream text = %q, want recovered", text)
	}
	if doneEvents != 1 {
		t.Fatalf("done events = %d, want 1", doneEvents)
	}
	if got := inner.calls.Load(); got != 2 {
		t.Fatalf("stream calls = %d, want 2", got)
	}
}

func TestReliableStreamingModelDoesNotReplayAfterPartialOutput(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{{events: []agentic.StreamEvent{
			{Type: agentic.StreamEventTextDelta, Delta: "partial"},
			{Type: agentic.StreamEventError, Error: errors.New("connection reset")},
		}}},
	}
	model := &reliableStreamingModel{reliableModel: &reliableModel{inner: inner}, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var text string
	var streamErr error
	for event := range stream.Events {
		if event.Type == agentic.StreamEventTextDelta {
			text += event.Delta
		}
		if event.Type == agentic.StreamEventError {
			streamErr = event.Error
		}
	}
	if text != "partial" {
		t.Fatalf("stream text = %q, want partial", text)
	}
	if streamErr == nil || !strings.Contains(streamErr.Error(), "connection reset") {
		t.Fatalf("stream error = %v, want connection reset", streamErr)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("stream calls = %d, want 1 (must not replay partial response)", got)
	}
}

func TestReliableStreamingModelDoesNotReplayPartialOutputWithErrorFinishReason(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{{events: []agentic.StreamEvent{
			{Type: agentic.StreamEventTextDelta, Delta: "partial"},
			{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonError},
		}}},
	}
	model := &reliableStreamingModel{reliableModel: &reliableModel{inner: inner}, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var text string
	var streamErr error
	for event := range stream.Events {
		if event.Type == agentic.StreamEventTextDelta {
			text += event.Delta
		}
		if event.Type == agentic.StreamEventError {
			streamErr = event.Error
		}
	}
	if text != "partial" {
		t.Fatalf("stream text = %q, want partial", text)
	}
	if streamErr == nil || !strings.Contains(streamErr.Error(), "finish_reason=error") {
		t.Fatalf("stream error = %v, want aborted finish reason", streamErr)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("stream calls = %d, want 1 (must not replay partial response)", got)
	}
}

func TestReliableStreamingModelDoesNotReplayAfterToolCallStarts(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{{events: []agentic.StreamEvent{
			{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-1", Name: "run_command"}},
			{Type: agentic.StreamEventError, Error: errors.New("connection reset")},
		}}},
	}
	model := &reliableStreamingModel{reliableModel: &reliableModel{inner: inner}, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	var toolCalls, streamErrors int
	for event := range stream.Events {
		if event.Type == agentic.StreamEventToolCallStart {
			toolCalls++
		}
		if event.Type == agentic.StreamEventError {
			streamErrors++
		}
	}
	if toolCalls != 1 {
		t.Fatalf("tool call start events = %d, want 1", toolCalls)
	}
	if streamErrors != 1 {
		t.Fatalf("stream errors = %d, want 1", streamErrors)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("stream calls = %d, want 1 (must not replay a tool call)", got)
	}
}

func TestRetryableProviderErrorClassification(t *testing.T) {
	cases := []struct {
		message string
		want    bool
	}{
		{"empty response from provider", true},
		{"provider returned status 503", true},
		{"Error code: 429 - rate limit exceeded", true},
		{"request timed out", true},
		{"provider returned status 401: unauthorized", false},
		{"400 Bad Request: No models loaded. Please load a model in the developer page", false},
		{"invalid_request_error: no models loaded", false},
		{"invalid model", false},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s", tc.message), func(t *testing.T) {
			if got := retryableProviderError(errors.New(tc.message)); got != tc.want {
				t.Fatalf("retryableProviderError() = %t, want %t", got, tc.want)
			}
		})
	}
}
