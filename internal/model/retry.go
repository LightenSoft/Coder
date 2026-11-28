package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/ubpat16/coder/internal/usage"
)

const (
	providerMaxRetries = 2
	providerRetryDelay = 250 * time.Millisecond
)

var errEmptyProviderResponse = errors.New("empty response from provider")

// reliableModel retries provider requests before their responses enter the
// agent execution loop. This boundary is important: retrying an entire agent
// run could execute tools more than once after a partially successful turn.
type reliableModel struct {
	inner           agentic.Model
	provider        string
	capture         usage.Capture
	maxOutputTokens int
}

// withOutputLimit applies the configured generation cap without mutating the
// caller's request. A smaller per-request limit is preserved; a larger one is
// clamped so every request, including compaction summaries, respects the cap.
func (m *reliableModel) withOutputLimit(req *agentic.ChatRequest) *agentic.ChatRequest {
	if req == nil || m.maxOutputTokens <= 0 ||
		(req.MaxTokens != nil && *req.MaxTokens <= m.maxOutputTokens) {
		return req
	}
	limited := *req
	limited.MaxTokens = agentic.Int(m.maxOutputTokens)
	return &limited
}

func (m *reliableModel) recordUsage(ctx context.Context, req *agentic.ChatRequest, attempt int, metrics usage.ModelUsage, started time.Time, succeeded bool, callErr error) {
	usage.CaptureRequest(ctx, m.capture, m.provider, req.Model, "", attempt, metrics, started, time.Now(), succeeded, callErr)
}

func (m *reliableModel) Name() string { return m.inner.Name() }

func (m *reliableModel) Request(ctx context.Context, req *agentic.ChatRequest) (*agentic.ChatResponse, error) {
	req = m.withOutputLimit(req)
	var lastErr error
	attempts := 0
	for attempt := 0; attempt <= providerMaxRetries; attempt++ {
		attempts++
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		started := time.Now()
		attemptCtx, cacheWrites := withCacheWriteObserver(ctx)
		response, requestErr := m.inner.Request(attemptCtx, req)
		metrics := usage.ModelUsage{}
		if response != nil {
			metrics = usage.MetricsFromUsage(&response.Usage)
		}
		metrics.CacheWriteInputTokens = max(metrics.CacheWriteInputTokens, cacheWrites.count())
		err := requestErr
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		} else if err == nil {
			err = validateProviderResponse(response)
		}
		m.recordUsage(ctx, req, attempt+1, metrics, started, err == nil, err)
		if err == nil {
			return response, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		lastErr = err
		if attempt == providerMaxRetries || !retryableProviderError(err) {
			break
		}
		slog.Warn("retrying provider request", "model", m.Name(), "attempt", attempt+1, "max_attempts", providerMaxRetries+1, "error", err)
		if err := waitProviderRetry(ctx, attempt); err != nil {
			return nil, err
		}
	}
	return nil, fmt.Errorf("provider %s failed after %d attempt(s): %w", m.Name(), attempts, lastErr)
}

// reliableStreamingModel preserves token streaming while only retrying when a
// failed stream has not emitted text or a tool call. Once usable output has
// been forwarded, the request is not replayed, preventing duplicate tool calls
// and duplicated user-visible content.
type reliableStreamingModel struct {
	*reliableModel
	inner agentic.StreamModel
}

func (m *reliableStreamingModel) RequestStream(ctx context.Context, req *agentic.ChatRequest) (*agentic.StreamResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req = m.withOutputLimit(req)

	out := make(chan agentic.StreamEvent, 64)
	stream := agentic.NewStreamResult(out)
	go func() {
		m.forwardStream(ctx, req, out)
	}()
	return stream, nil
}

func (m *reliableStreamingModel) forwardStream(ctx context.Context, req *agentic.ChatRequest, out chan<- agentic.StreamEvent) {
	defer close(out)

	var lastErr error
	attempts := 0
	for attempt := 0; attempt <= providerMaxRetries; attempt++ {
		attempts++
		if err := ctx.Err(); err != nil {
			sendTerminalStreamEvent(out, agentic.StreamEvent{Type: agentic.StreamEventError, Error: err})
			return
		}

		started := time.Now()
		metrics := usage.ModelUsage{}
		attemptCtx, cancelAttempt := context.WithCancel(ctx)
		attemptCtx, cacheWrites := withCacheWriteObserver(attemptCtx)
		upstream, err := m.inner.RequestStream(attemptCtx, req)
		if err != nil {
			metrics.CacheWriteInputTokens = max(metrics.CacheWriteInputTokens, cacheWrites.count())
			cancelAttempt()
			m.recordUsage(ctx, req, attempt+1, metrics, started, false, err)
			lastErr = err
			if attempt == providerMaxRetries || !retryableProviderError(err) {
				break
			}
			m.logRetry(attempt, err)
			if err := waitProviderRetry(ctx, attempt); err != nil {
				lastErr = err
				break
			}
			continue
		}
		if upstream == nil || upstream.Events == nil {
			metrics.CacheWriteInputTokens = max(metrics.CacheWriteInputTokens, cacheWrites.count())
			cancelAttempt()
			lastErr = errEmptyProviderResponse
			m.recordUsage(ctx, req, attempt+1, metrics, started, false, lastErr)
			if attempt == providerMaxRetries {
				break
			}
			m.logRetry(attempt, lastErr)
			if err := waitProviderRetry(ctx, attempt); err != nil {
				lastErr = err
				break
			}
			continue
		}

		var leading []agentic.StreamEvent
		usableOutput := false
		retryAttempt := false
		streamOpen := true
		attemptRecorded := false
		recordAttempt := func(succeeded bool, callErr error) {
			if attemptRecorded {
				return
			}
			attemptRecorded = true
			metrics.CacheWriteInputTokens = max(metrics.CacheWriteInputTokens, cacheWrites.count())
			m.recordUsage(ctx, req, attempt+1, metrics, started, succeeded, callErr)
		}
		for streamOpen {
			select {
			case <-ctx.Done():
				recordAttempt(false, ctx.Err())
				cancelAttempt()
				sendTerminalStreamEvent(out, agentic.StreamEvent{Type: agentic.StreamEventError, Error: ctx.Err()})
				return
			case event, ok := <-upstream.Events:
				if !ok {
					streamOpen = false
					continue
				}
				if event.Usage != nil {
					metrics = usage.MetricsFromUsage(event.Usage)
				}
				if event.Type == agentic.StreamEventError || (event.Type == agentic.StreamEventDone && event.FinishReason == agentic.FinishReasonError) {
					if event.Error != nil {
						lastErr = event.Error
					} else {
						lastErr = fmt.Errorf("%w (finish_reason=error)", errEmptyProviderResponse)
					}
					if !usableOutput && attempt < providerMaxRetries && retryableProviderError(lastErr) {
						retryAttempt = true
						streamOpen = false
						continue
					}
					recordAttempt(false, lastErr)
					cancelAttempt()
					sendTerminalStreamEvent(out, agentic.StreamEvent{Type: agentic.StreamEventError, Error: fmt.Errorf("provider %s: %w", m.Name(), lastErr)})
					return
				}

				if !usableOutput && streamEventHasUsableOutput(event) {
					usableOutput = true
					for _, pending := range leading {
						if !sendStreamEvent(ctx, out, pending) {
							recordAttempt(false, ctx.Err())
							cancelAttempt()
							return
						}
					}
					leading = nil
				}
				if !usableOutput {
					// Hold prelude events until real output arrives so a retry does not
					// leak duplicated thinking or an empty completion event.
					leading = append(leading, event)
					continue
				}
				if !sendStreamEvent(ctx, out, event) {
					recordAttempt(false, ctx.Err())
					cancelAttempt()
					return
				}
			}
		}

		if retryAttempt {
			// Cancel the failed provider request before draining its remaining events.
			// This releases the HTTP stream and prevents an abandoned producer goroutine.
			recordAttempt(false, lastErr)
			cancelAttempt()
			drainProviderStream(ctx, upstream.Events)
			if ctx.Err() != nil {
				lastErr = ctx.Err()
				break
			}
			m.logRetry(attempt, lastErr)
			if err := waitProviderRetry(ctx, attempt); err != nil {
				lastErr = err
				break
			}
			continue
		}

		cancelAttempt()
		if !usableOutput && !containsContentFilter(leading) {
			lastErr = emptyStreamResponseError(leading)
			recordAttempt(false, lastErr)
			if attempt < providerMaxRetries {
				m.logRetry(attempt, lastErr)
				if err := waitProviderRetry(ctx, attempt); err != nil {
					lastErr = err
					break
				}
				continue
			}
			sendTerminalStreamEvent(out, agentic.StreamEvent{Type: agentic.StreamEventError, Error: fmt.Errorf("provider %s failed after %d attempt(s): %w", m.Name(), attempt+1, lastErr)})
			return
		}

		for _, pending := range leading {
			if !sendStreamEvent(ctx, out, pending) {
				recordAttempt(false, ctx.Err())
				return
			}
		}
		recordAttempt(true, nil)
		return
	}

	if lastErr == nil {
		lastErr = errEmptyProviderResponse
	}
	sendTerminalStreamEvent(out, agentic.StreamEvent{Type: agentic.StreamEventError, Error: fmt.Errorf("provider %s failed after %d attempt(s): %w", m.Name(), attempts, lastErr)})
}

func (m *reliableStreamingModel) logRetry(attempt int, err error) {
	slog.Warn("retrying provider stream", "model", m.Name(), "attempt", attempt+1, "max_attempts", providerMaxRetries+1, "error", err)
}

func validateProviderResponse(response *agentic.ChatResponse) error {
	if response == nil {
		return errEmptyProviderResponse
	}
	if response.FinishReason == agentic.FinishReasonError {
		return fmt.Errorf("provider returned an aborted response (response_id=%q finish_reason=%q raw_finish_reason=%q): %w", response.ID, response.FinishReason, response.RawFinishReason, errEmptyProviderResponse)
	}
	if response.FinishReason == agentic.FinishReasonContentFilter {
		return nil
	}
	if strings.TrimSpace(response.Message.GetTextContent()) == "" && len(response.Message.GetToolUses()) == 0 {
		return fmt.Errorf("%w (response_id=%q finish_reason=%q raw_finish_reason=%q)", errEmptyProviderResponse, response.ID, response.FinishReason, response.RawFinishReason)
	}
	return nil
}

func emptyStreamResponseError(events []agentic.StreamEvent) error {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == agentic.StreamEventDone {
			return fmt.Errorf("%w (finish_reason=%q)", errEmptyProviderResponse, events[i].FinishReason)
		}
	}
	return errEmptyProviderResponse
}

func streamEventHasUsableOutput(event agentic.StreamEvent) bool {
	switch event.Type {
	case agentic.StreamEventTextDelta:
		return strings.TrimSpace(event.Delta) != ""
	case agentic.StreamEventToolCallStart:
		return event.ToolUse != nil
	case agentic.StreamEventToolCallDelta:
		return event.Delta != ""
	default:
		return false
	}
}

func containsContentFilter(events []agentic.StreamEvent) bool {
	for _, event := range events {
		if event.Type == agentic.StreamEventDone && event.FinishReason == agentic.FinishReasonContentFilter {
			return true
		}
	}
	return false
}

func drainProviderStream(ctx context.Context, events <-chan agentic.StreamEvent) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		}
	}
}

func sendTerminalStreamEvent(out chan<- agentic.StreamEvent, event agentic.StreamEvent) {
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case out <- event:
	case <-timer.C:
	}
}

func sendStreamEvent(ctx context.Context, out chan<- agentic.StreamEvent, event agentic.StreamEvent) bool {
	select {
	case out <- event:
		return true
	case <-ctx.Done():
		return false
	}
}

func retryableProviderError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}

	message := strings.ToLower(err.Error())
	for _, permanent := range []string{
		"status 400", "status code 400", "error code: 400",
		"status 401", "status code 401", "error code: 401",
		"status 403", "status code 403", "error code: 403",
		"status 404", "status code 404", "error code: 404",
		"status 405", "status code 405", "error code: 405",
		"status 422", "status code 422", "error code: 422",
		"bad request", "invalid_request_error", "invalid api key", "invalid_api_key", "unauthorized",
		"forbidden", "model not found", "unsupported model", "context length exceeded",
		"no models loaded", "no model loaded", "please load a model", "model is not loaded",
	} {
		if strings.Contains(message, permanent) {
			return false
		}
	}
	if errors.Is(err, errEmptyProviderResponse) {
		return true
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) {
		return true
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	for _, transient := range []string{
		"empty response", "no usable response", "unexpected eof", "unexpected end of json input", "connection reset",
		"connection refused", "broken pipe", "temporarily unavailable", "temporary failure",
		"timeout", "timed out", "deadline exceeded",
		"status 408", "status code 408", "error code: 408",
		"status 425", "status code 425", "error code: 425",
		"status 429", "status code 429", "error code: 429", "http 429", "rate limit", "too many requests",
		"status 500", "status code 500", "error code: 500", "500 internal server error",
		"status 502", "status code 502", "error code: 502", "502 bad gateway",
		"status 503", "status code 503", "error code: 503", "503 service unavailable",
		"status 504", "status code 504", "error code: 504", "504 gateway timeout",
		"server error", "bad gateway", "service unavailable", "gateway timeout",
	} {
		if strings.Contains(message, transient) {
			return true
		}
	}
	return false
}

func waitProviderRetry(ctx context.Context, attempt int) error {
	delay := providerRetryDelay << attempt
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
