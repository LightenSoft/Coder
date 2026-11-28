package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/usage"
)

type fakeModel struct {
	responses []*agentic.ChatResponse
	errors    []error
	calls     atomic.Int32
	lastReq   *agentic.ChatRequest
}

func (m *fakeModel) Name() string { return "fake:test" }

func (m *fakeModel) Request(_ context.Context, req *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.lastReq = req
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

func (m *fakeStreamModel) RequestStream(_ context.Context, req *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.lastReq = req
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

type contextInspectingModel struct {
	deadlineSeen bool
	calls        atomic.Int32
}

func (m *contextInspectingModel) Name() string { return "fake:context-inspecting" }

func (m *contextInspectingModel) Request(ctx context.Context, _ *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	m.calls.Add(1)
	_, m.deadlineSeen = ctx.Deadline()
	return &agentic.ChatResponse{Message: agentic.NewTextMessage(agentic.RoleAssistant, "finished")}, nil
}

func (m *contextInspectingModel) RequestStream(ctx context.Context, _ *agentic.ChatRequest) (*agentic.StreamResult, error) {
	m.calls.Add(1)
	_, m.deadlineSeen = ctx.Deadline()
	ch := make(chan agentic.StreamEvent, 2)
	ch <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "finished"}
	ch <- agentic.StreamEvent{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop}
	close(ch)
	return agentic.NewStreamResult(ch), nil
}

func TestReliableModelDoesNotAddRequestDeadline(t *testing.T) {
	inner := &contextInspectingModel{}
	model := &reliableModel{inner: inner}

	if _, err := model.Request(context.Background(), &agentic.ChatRequest{}); err != nil {
		t.Fatalf("Request() error = %v", err)
	}
	if inner.deadlineSeen {
		t.Fatal("Request() added a deadline; model generation must be unbounded by default")
	}
}

func TestReliableStreamingModelDoesNotAddRequestDeadline(t *testing.T) {
	inner := &contextInspectingModel{}
	reliable := &reliableModel{inner: inner}
	model := &reliableStreamingModel{reliableModel: reliable, inner: inner}

	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	for event := range stream.Events {
		if event.Type == agentic.StreamEventError {
			t.Fatalf("stream emitted error: %v", event.Error)
		}
	}
	if inner.deadlineSeen {
		t.Fatal("RequestStream() added a deadline; model generation must be unbounded by default")
	}
}

func TestReliableModelAppliesConfiguredOutputLimit(t *testing.T) {
	tests := []struct {
		name      string
		requested *int
		want      int
	}{
		{name: "default request limit", want: 128},
		{name: "preserve lower request limit", requested: agentic.Int(64), want: 64},
		{name: "clamp higher request limit", requested: agentic.Int(256), want: 128},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			inner := &fakeModel{responses: []*agentic.ChatResponse{{Message: agentic.NewTextMessage(agentic.RoleAssistant, "ok")}}}
			model := &reliableModel{inner: inner, maxOutputTokens: 128}
			request := &agentic.ChatRequest{MaxTokens: tc.requested}
			if _, err := model.Request(context.Background(), request); err != nil {
				t.Fatalf("Request() error = %v", err)
			}
			if inner.lastReq.MaxTokens == nil || *inner.lastReq.MaxTokens != tc.want {
				t.Fatalf("provider max tokens = %v, want %d", inner.lastReq.MaxTokens, tc.want)
			}
			if request.MaxTokens != tc.requested {
				t.Fatal("Request() mutated the caller's request")
			}
		})
	}
}

func TestReliableStreamingModelAppliesConfiguredOutputLimit(t *testing.T) {
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{{events: []agentic.StreamEvent{
			{Type: agentic.StreamEventTextDelta, Delta: "ok"},
			{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
		}}},
	}
	reliable := &reliableModel{inner: inner, maxOutputTokens: 4096}
	model := &reliableStreamingModel{reliableModel: reliable, inner: inner}
	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	for event := range stream.Events {
		if event.Type == agentic.StreamEventError {
			t.Fatalf("stream emitted error: %v", event.Error)
		}
	}
	if inner.lastReq == nil || inner.lastReq.MaxTokens == nil || *inner.lastReq.MaxTokens != 4096 {
		t.Fatalf("stream max tokens = %v, want 4096", inner.lastReq)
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
		{"openai responses stream: unexpected end of JSON input", true},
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

type memoryUsageRecorder struct {
	mu      sync.Mutex
	records []usage.Record
}

func (r *memoryUsageRecorder) Record(_ context.Context, record usage.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, record)
	return nil
}

func (r *memoryUsageRecorder) snapshot() []usage.Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]usage.Record(nil), r.records...)
}

func TestReliableModelCapturesEachRetryAttempt(t *testing.T) {
	inner := &fakeModel{responses: []*agentic.ChatResponse{
		{
			Message:      agentic.NewTextMessage(agentic.RoleAssistant, "partial"),
			Usage:        agentic.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, ReasoningTokens: 10},
			FinishReason: agentic.FinishReasonError,
		},
		{
			Message: agentic.NewTextMessage(agentic.RoleAssistant, "complete"),
			Usage:   agentic.Usage{PromptTokens: 200, CompletionTokens: 40, TotalTokens: 240},
		},
	}}
	recorder := &memoryUsageRecorder{}
	model := &reliableModel{
		inner: inner, provider: "openai",
		capture: usage.Capture{Recorder: recorder},
	}
	request := &agentic.ChatRequest{Model: "gpt-test", Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "hello")}}
	if _, err := model.Request(context.Background(), request); err != nil {
		t.Fatalf("Request() error = %v", err)
	}

	records := recorder.snapshot()
	if len(records) != 2 {
		t.Fatalf("captured records = %d, want 2: %#v", len(records), records)
	}
	if records[0].Attempt != 1 || records[0].Succeeded || records[0].InputTokens != 100 || records[0].ReasoningTokens != 10 {
		t.Fatalf("first attempt usage = %#v", records[0])
	}
	if records[1].Attempt != 2 || !records[1].Succeeded || records[1].InputTokens != 200 || records[1].OutputTokens != 40 {
		t.Fatalf("second attempt usage = %#v", records[1])
	}
}

func TestReliableStreamingModelCapturesUsageOnEachAttempt(t *testing.T) {
	firstUsage := &agentic.Usage{PromptTokens: 50, CompletionTokens: 5, TotalTokens: 55}
	secondUsage := &agentic.Usage{PromptTokens: 80, CompletionTokens: 15, TotalTokens: 95, ReasoningTokens: 7}
	inner := &fakeStreamModel{
		fakeModel: &fakeModel{},
		streams: []streamAttempt{
			{events: []agentic.StreamEvent{{Type: agentic.StreamEventError, Error: errors.New("unexpected end of JSON input"), Usage: firstUsage}}},
			{events: []agentic.StreamEvent{
				{Type: agentic.StreamEventTextDelta, Delta: "done"},
				{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop, Usage: secondUsage},
			}},
		},
	}
	recorder := &memoryUsageRecorder{}
	reliable := &reliableModel{
		inner: inner, provider: "openai",
		capture: usage.Capture{Recorder: recorder},
	}
	model := &reliableStreamingModel{reliableModel: reliable, inner: inner}
	stream, err := model.RequestStream(context.Background(), &agentic.ChatRequest{
		Model: "gpt-test", Messages: []agentic.Message{agentic.NewTextMessage(agentic.RoleUser, "hello")},
	})
	if err != nil {
		t.Fatalf("RequestStream() error = %v", err)
	}
	for event := range stream.Events {
		if event.Type == agentic.StreamEventError {
			t.Fatalf("stream error = %v", event.Error)
		}
	}

	records := recorder.snapshot()
	if len(records) != 2 {
		t.Fatalf("captured records = %d, want 2: %#v", len(records), records)
	}
	if records[0].Attempt != 1 || records[0].Succeeded || records[0].InputTokens != 50 {
		t.Fatalf("first stream attempt usage = %#v", records[0])
	}
	if records[1].Attempt != 2 || !records[1].Succeeded || records[1].InputTokens != 80 || records[1].ReasoningTokens != 7 {
		t.Fatalf("second stream attempt usage = %#v", records[1])
	}
}
