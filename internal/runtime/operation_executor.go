package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	agentic "github.com/regularkevvv/agentic"

	activityevents "github.com/ubpat16/coder/internal/activity"
	coderagent "github.com/ubpat16/coder/internal/agent"
	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/session"
)

// agentRuntime is the narrow execution surface required by the operation
// adapters. The concrete implementation is internal/agent.Engine.
type agentRuntime interface {
	RunStream(context.Context, string, string, []agentic.Message) (*agentic.StreamResult, []string, error)
	RecoverSession(context.Context, string, []agentic.Message) ([]agentic.Message, []string, error)
	RecoverSessionDetails(context.Context, string, []agentic.Message) (coderagent.RecoveryDetails, []string, error)
	CloseSession(context.Context, string) error
}

type agentSessionSnapshotter interface {
	SnapshotSession(context.Context, string, []agentic.Message) ([]byte, coderagent.RecoveryDetails, error)
}

// agentRuntimeHolder keeps the operation service pointed at the currently
// selected model engine. Model switching replaces the target atomically;
// already-running operations retain the engine they started with.
type agentRuntimeHolder struct {
	mu     sync.RWMutex
	engine agentRuntime
}

func (h *agentRuntimeHolder) Set(engine agentRuntime) {
	h.mu.Lock()
	h.engine = engine
	h.mu.Unlock()
}

func (h *agentRuntimeHolder) current() agentRuntime {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.engine
}

func (h *agentRuntimeHolder) RunStream(
	ctx context.Context,
	conversationID string,
	prompt string,
	history []agentic.Message,
) (*agentic.StreamResult, []string, error) {
	engine := h.current()
	if engine == nil {
		return nil, nil, errors.New("no active agent engine is configured")
	}
	return engine.RunStream(ctx, conversationID, prompt, history)
}

func (h *agentRuntimeHolder) RecoverSession(
	ctx context.Context,
	conversationID string,
	history []agentic.Message,
) ([]agentic.Message, []string, error) {
	engine := h.current()
	if engine == nil {
		return nil, nil, errors.New("no active agent engine is configured")
	}
	return engine.RecoverSession(ctx, conversationID, history)
}

func (h *agentRuntimeHolder) RecoverSessionDetails(
	ctx context.Context,
	conversationID string,
	history []agentic.Message,
) (coderagent.RecoveryDetails, []string, error) {
	engine := h.current()
	if engine == nil {
		return coderagent.RecoveryDetails{}, nil, errors.New("no active agent engine is configured")
	}
	return engine.RecoverSessionDetails(ctx, conversationID, history)
}

func (h *agentRuntimeHolder) CloseSession(ctx context.Context, conversationID string) error {
	engine := h.current()
	if engine == nil {
		return nil
	}
	return engine.CloseSession(ctx, conversationID)
}

func (h *agentRuntimeHolder) SnapshotSession(
	ctx context.Context,
	conversationID string,
	history []agentic.Message,
) ([]byte, coderagent.RecoveryDetails, error) {
	engine := h.current()
	if engine == nil {
		return nil, coderagent.RecoveryDetails{}, errors.New("no active agent engine is configured")
	}
	snapshotter, ok := engine.(agentSessionSnapshotter)
	if !ok {
		return nil, coderagent.RecoveryDetails{}, errors.New("active agent engine does not support checkpoint snapshots")
	}
	return snapshotter.SnapshotSession(ctx, conversationID, history)
}

// conversationForSession resolves the current Agentic generation while
// importing legacy CLI history only when the durable harness has not yet been
// initialized for that generation.
func conversationForSession(store *session.Store, sessionID string) (string, []agentic.Message, error) {
	conversationID := sessionID
	if store == nil {
		return conversationID, nil, nil
	}
	resolvedID, err := store.LoadConversationID(sessionID)
	if err != nil {
		return "", nil, fmt.Errorf("load session conversation generation: %w", err)
	}
	conversationID = resolvedID

	data, err := store.LoadHistory(sessionID)
	if err != nil {
		return "", nil, fmt.Errorf("load legacy session history: %w", err)
	}
	if len(data) == 0 {
		return conversationID, nil, nil
	}
	history, err := agentic.LoadHistory(data)
	if err != nil {
		return "", nil, fmt.Errorf("decode legacy session history: %w", err)
	}
	return conversationID, history.Messages, nil
}

const (
	operationActivityBufferSize = 256
	maxToolOutputPreviewBytes   = 16 * 1024
	maxAssistantTextEventBytes  = 16 * 1024
)

type agentOperationExecutor struct {
	agent    agentRuntime
	activity *activityevents.Broker
	sessions *session.Store
}

func (x agentOperationExecutor) ExecuteOperation(
	ctx context.Context,
	operation engine.Operation,
	prompt string,
	emit func(engine.Event),
) (engine.OperationResult, error) {
	var activityEvents <-chan activityevents.Event
	var unsubscribeActivity func()
	if x.activity != nil {
		events, unsubscribe, err := x.activity.Subscribe(operation.SessionID, operationActivityBufferSize)
		if err != nil {
			return engine.OperationResult{}, fmt.Errorf("subscribe to tool activity: %w", err)
		}
		activityEvents, unsubscribeActivity = events, unsubscribe
	}
	if unsubscribeActivity != nil {
		defer unsubscribeActivity()
	}

	var planEvents <-chan session.PlanEvent
	var unsubscribePlans func()
	if x.sessions != nil {
		planEvents, unsubscribePlans = x.sessions.SubscribePlanEvents()
	}
	if unsubscribePlans != nil {
		defer unsubscribePlans()
	}

	ctx = session.WithID(ctx, operation.SessionID)
	conversationID, history, err := conversationForSession(x.sessions, operation.SessionID)
	if err != nil {
		return engine.OperationResult{}, err
	}
	if x.sessions != nil && operation.RetryOfOperationID == "" {
		if err := x.sessions.Append(operation.SessionID, session.Record{
			Type: "user", Content: prompt, Status: "accepted",
		}); err != nil {
			return engine.OperationResult{}, fmt.Errorf("persist accepted user prompt: %w", err)
		}
	}
	stream, uncertainTools, err := x.agent.RunStream(ctx, conversationID, prompt, history)
	result := engine.OperationResult{Warnings: append([]string(nil), uncertainTools...)}
	if err != nil {
		return result, err
	}
	if stream == nil || stream.Events == nil {
		return result, errors.New("agent returned an empty execution stream")
	}

	var assistantText strings.Builder
	var pendingText strings.Builder
	toolNames := make(map[string]string)
	toolAttempts := make(map[string]int)
	outputStreams := make(map[string]*safeToolOutputStream)
	outputStreamGap := false
	processActivity := func(value activityevents.Event) {
		switch value.Type {
		case activityevents.EventStarted:
			if value.CallID != "" {
				toolAttempts[value.CallID] = value.Attempt
				if value.Name != "" {
					toolNames[value.CallID] = value.Name
				}
			}
		case activityevents.EventOutput:
			if outputStreamGap || value.CallID == "" {
				return
			}
			name := value.Name
			if name == "" {
				name = toolNames[value.CallID]
			}
			if name != "run_command" {
				return
			}
			stream := outputStreams[value.CallID]
			if stream == nil {
				stream = &safeToolOutputStream{}
				outputStreams[value.CallID] = stream
			}
			for _, text := range stream.Push(value.Output) {
				emit(engine.Event{Type: engine.EventToolOutputDelta, ToolOutput: &engine.ToolOutputDelta{
					CallID: value.CallID, Name: name, Attempt: toolAttempts[value.CallID],
					Text: text, OccurredAt: value.At,
				}})
			}
			return
		case activityevents.EventExecutionFinished:
			if stream := outputStreams[value.CallID]; stream != nil {
				name := value.Name
				if name == "" {
					name = toolNames[value.CallID]
				}
				for _, text := range stream.Flush() {
					emit(engine.Event{Type: engine.EventToolOutputDelta, ToolOutput: &engine.ToolOutputDelta{
						CallID: value.CallID, Name: name, Attempt: toolAttempts[value.CallID],
						Text: text, OccurredAt: value.At,
					}})
				}
				delete(outputStreams, value.CallID)
			}
		case activityevents.EventGap:
			// A gap may have hidden the beginning of a credential. Drop all
			// remaining command output instead of restarting mid-stream.
			outputStreamGap = true
			clear(outputStreams)
		}
		if event, mapped := mapActivityEvent(value); mapped {
			emit(event)
		}
	}
	flushOutputStreams := func() {
		for callID, stream := range outputStreams {
			for _, text := range stream.Flush() {
				emit(engine.Event{Type: engine.EventToolOutputDelta, ToolOutput: &engine.ToolOutputDelta{
					CallID: callID, Name: toolNames[callID], Attempt: toolAttempts[callID], Text: text,
				}})
			}
		}
		clear(outputStreams)
	}
	var streamErr error
	var terminalProgress *engine.Event
	flushNarration := func() {
		content := strings.TrimSpace(pendingText.String())
		pendingText.Reset()
		if content == "" {
			return
		}
		emit(engine.Event{
			Type: engine.EventNarrationDelta,
			Text: &engine.TextDelta{Channel: engine.TextChannelNarration, Text: content},
		})
	}
	streamEvents := stream.Events
	ctxDone := ctx.Done()

	for streamEvents != nil {
		select {
		case value, ok := <-streamEvents:
			if !ok {
				streamEvents = nil
				continue
			}
			// Assistant text is held until the next tool boundary or stream
			// completion. Text preceding a tool call is visible narration;
			// text left when a successful run finishes is the final answer.
			if value.Type == agentic.StreamEventTextDelta {
				pendingText.WriteString(value.Delta)
				continue
			}
			if value.Type == agentic.StreamEventToolCallStart &&
				value.ToolUse != nil && value.ToolUse.ID != "" {
				flushNarration()
			}
			event, mapped, eventErr := mapAgentStreamEvent(value, toolNames)
			if mapped {
				if event.Type == engine.EventExecutionProgress &&
					event.Progress != nil &&
					(event.Progress.Phase == engine.ProgressRunCompleted || event.Progress.Phase == engine.ProgressRunFailed) {
					terminalProgress = &event
				} else {
					emit(event)
				}
			}
			if eventErr != nil {
				streamErr = eventErr
			}

		case value, ok := <-activityEvents:
			if !ok {
				activityEvents = nil
				continue
			}
			processActivity(value)

		case value, ok := <-planEvents:
			if !ok {
				planEvents = nil
				continue
			}
			if value.SessionID == operation.SessionID {
				if event, ok := mapPlanEvent(x.sessions, value); ok {
					emit(event)
				}
			}

		case <-ctxDone:
			// Continue draining the agent stream so its terminal result and
			// final tool/plan notifications remain ordered before completion.
			ctxDone = nil
		}
	}

	// Classify the last assistant text only after the run outcome is known.
	// A failed or cancelled partial response remains a working update and must
	// never be persisted as a completed assistant answer.
	snapshot, hasSnapshot := stream.Snapshot()
	completedSuccessfully := streamErr == nil && ctx.Err() == nil &&
		(!hasSnapshot || snapshot.Status == agentic.ExecutionCompleted)
	var finalAssistantText string
	if completedSuccessfully {
		finalAssistantText = pendingText.String()
		if strings.TrimSpace(finalAssistantText) != "" {
			assistantText.WriteString(finalAssistantText)
		}
	} else {
		flushNarration()
	}

	// The Agentic stream closes only after its prompt and durable snapshot have
	// settled. Drain already-published side-channel notifications before
	// unsubscribing so the last tool result and plan revision are not lost.
	drainActivityEvents(activityEvents, processActivity)
	flushOutputStreams()
	drainPlanEvents(planEvents, operation.SessionID, x.sessions, emit)
	if strings.TrimSpace(finalAssistantText) != "" {
		emitAssistantText(finalAssistantText, emit)
	}
	if terminalProgress != nil {
		emit(*terminalProgress)
	}

	result.FinalMessage = assistantText.String()
	if streamErr != nil {
		return result, streamErr
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if hasSnapshot && snapshot.Status != agentic.ExecutionCompleted {
		return result, fmt.Errorf("agent execution ended with status %d", snapshot.Status)
	}
	if x.sessions != nil {
		transcriptSaved := true
		if strings.TrimSpace(result.FinalMessage) != "" {
			if err := x.sessions.Append(operation.SessionID, session.Record{
				Type: "assistant", Content: result.FinalMessage, Status: "complete",
			}); err != nil {
				transcriptSaved = false
				result.Warnings = append(result.Warnings, "The completed assistant response could not be added to the durable session transcript; no conversation checkpoint was saved.")
			}
		}
		if transcriptSaved {
			if snapshotter, ok := x.agent.(agentSessionSnapshotter); ok {
				historySnapshot, details, snapshotErr := snapshotter.SnapshotSession(ctx, conversationID, history)
				if snapshotErr != nil {
					result.Warnings = append(result.Warnings, "The completed turn could not be captured as a conversation checkpoint: "+snapshotErr.Error())
				} else if _, saveErr := x.sessions.SaveCheckpoint(
					operation.SessionID,
					operation.ID,
					historySnapshot,
					details.JournalCursor,
					details.MessageCount,
				); saveErr != nil {
					result.Warnings = append(result.Warnings, "The completed turn could not be persisted as a conversation checkpoint: "+saveErr.Error())
				}
			}
		}
	}
	return result, nil
}

// emitAssistantText preserves the final response while keeping each wire
// event comfortably below the protocol frame limit. UTF-8 runes are never split.
func emitAssistantText(content string, emit func(engine.Event)) {
	for len(content) > maxAssistantTextEventBytes {
		end := maxAssistantTextEventBytes
		for end > 0 && !utf8.RuneStart(content[end]) {
			end--
		}
		if end == 0 {
			end = maxAssistantTextEventBytes
		}
		emit(engine.Event{
			Type: engine.EventAssistantDelta,
			Text: &engine.TextDelta{Channel: engine.TextChannelAssistant, Text: content[:end]},
		})
		content = content[end:]
	}
	if content != "" {
		emit(engine.Event{
			Type: engine.EventAssistantDelta,
			Text: &engine.TextDelta{Channel: engine.TextChannelAssistant, Text: content},
		})
	}
}

func drainActivityEvents(events <-chan activityevents.Event, process func(activityevents.Event)) {
	for events != nil {
		select {
		case value, ok := <-events:
			if !ok {
				return
			}
			process(value)
		default:
			return
		}
	}
}

func drainPlanEvents(events <-chan session.PlanEvent, sessionID string, store *session.Store, emit func(engine.Event)) {
	for events != nil {
		select {
		case value, ok := <-events:
			if !ok {
				return
			}
			if value.SessionID != sessionID {
				continue
			}
			if event, mapped := mapPlanEvent(store, value); mapped {
				emit(event)
			}
		default:
			return
		}
	}
}

// mapPlanEvent reloads both durable plan documents. Plan notifications are
// intentionally coalesced by Store, so forwarding their individual fields
// could omit the plan or workflow update that was displaced in the queue.
func mapPlanEvent(store *session.Store, notification session.PlanEvent) (engine.Event, bool) {
	update := &engine.PlanUpdate{SessionID: notification.SessionID}
	found := false

	plan, planErr := store.LoadPlan(notification.SessionID)
	if planErr == nil {
		update.Revision = plan.Revision
		update.Status = string(plan.Status)
		found = true
	} else if !errors.Is(planErr, session.ErrPlanNotFound) {
		return engine.Event{
			Type: engine.EventExecutionProgress,
			Progress: &engine.ExecutionProgress{
				Phase:   engine.ProgressPlanSnapshotUnavailable,
				Message: activityevents.FormatText(planErr.Error()),
			},
		}, true
	}

	workflow, workflowErr := store.LoadPlanningWorkflow(notification.SessionID)
	if workflowErr == nil {
		update.WorkflowRevision = workflow.Revision
		update.WorkflowStage = string(workflow.Stage)
		found = true
	} else if !errors.Is(workflowErr, session.ErrPlanningNotFound) {
		return engine.Event{
			Type: engine.EventExecutionProgress,
			Progress: &engine.ExecutionProgress{
				Phase:   engine.ProgressPlanSnapshotUnavailable,
				Message: activityevents.FormatText(workflowErr.Error()),
			},
		}, true
	}
	if !found {
		return engine.Event{}, false
	}
	return engine.Event{Type: engine.EventPlanUpdated, Plan: update}, true
}

func mapAgentStreamEvent(
	value agentic.StreamEvent,
	toolNames map[string]string,
) (engine.Event, bool, error) {
	switch value.Type {
	case agentic.StreamEventTextDelta:
		// The executor buffers these fragments and classifies them only when
		// it reaches a tool boundary or knows the run completed successfully.
		return engine.Event{}, false, nil

	case agentic.StreamEventThinkingDelta:
		if value.Delta == "" {
			return engine.Event{}, false, nil
		}
		return engine.Event{
			Type: engine.EventThinkingDelta,
			Text: &engine.TextDelta{Channel: engine.TextChannelThinking, Text: value.Delta},
		}, true, nil

	case agentic.StreamEventToolCallStart:
		if value.ToolUse == nil || value.ToolUse.ID == "" {
			return engine.Event{}, false, nil
		}
		toolNames[value.ToolUse.ID] = value.ToolUse.Name
		return engine.Event{
			Type: engine.EventToolActivity,
			Tool: &engine.ToolActivity{
				CallID: value.ToolUse.ID,
				Name:   value.ToolUse.Name,
				State:  engine.ToolActivityPlanned,
			},
		}, true, nil

	case agentic.StreamEventToolCallDelta:
		// Raw JSON argument fragments are intentionally not forwarded. The
		// activity instrumentation provides a redacted ArgumentsPreview when
		// the admitted tool handler starts.
		return engine.Event{}, false, nil

	case agentic.StreamEventToolResult:
		if value.ToolCallID == "" {
			return engine.Event{}, false, nil
		}
		result, originalBytes, truncated := activityevents.FormatOutputPreview(value.Delta, maxToolOutputPreviewBytes)
		return engine.Event{
			Type: engine.EventToolResultCommitted,
			Tool: &engine.ToolActivity{
				CallID:          value.ToolCallID,
				Name:            toolNames[value.ToolCallID],
				State:           engine.ToolActivityResultCommitted,
				ResultPreview:   result,
				OutputBytes:     originalBytes,
				OutputTruncated: truncated,
			},
		}, true, nil

	case agentic.StreamEventDone:
		progress := &engine.ExecutionProgress{
			Phase:        engine.ProgressRunCompleted,
			FinishReason: string(value.FinishReason),
		}
		return engine.Event{Type: engine.EventExecutionProgress, Progress: progress}, true, nil

	case agentic.StreamEventError:
		err := value.Error
		if err == nil {
			err = errors.New("agent stream reported an unspecified error")
		}
		if errors.Is(err, context.Canceled) {
			return engine.Event{}, false, err
		}
		return engine.Event{
			Type: engine.EventExecutionProgress,
			Progress: &engine.ExecutionProgress{
				Phase:   engine.ProgressRunFailed,
				Message: activityevents.FormatText(err.Error()),
			},
		}, true, err

	default:
		// Unknown Agentic stream events are ignored. The engine's operation
		// terminal events remain authoritative for completion and failure.
		return engine.Event{}, false, nil
	}
}

func mapActivityEvent(value activityevents.Event) (engine.Event, bool) {
	if value.Type == activityevents.EventTerminalHandoffProposed {
		if value.Handoff == nil || value.Handoff.CallID == "" {
			return engine.Event{}, false
		}
		return engine.Event{
			Type: engine.EventTerminalHandoffProposed,
			Handoff: &engine.TerminalHandoffProposal{
				ID:               value.Handoff.CallID,
				CallID:           value.Handoff.CallID,
				Command:          value.Handoff.Command,
				WorkingDirectory: value.Handoff.WorkingDirectory,
				CreatedAt:        value.Handoff.At,
			},
		}, true
	}
	if value.Type == activityevents.EventGap {
		return engine.Event{
			Type: engine.EventObservationGap,
			Progress: &engine.ExecutionProgress{
				Phase:   engine.ProgressActivityGap,
				Message: "Some tool activity notifications were dropped because the bounded observer queue was full. This activity telemetry is not durably retained; treat the activity history for this operation as incomplete.",
			},
		}, true
	}

	tool := &engine.ToolActivity{
		CallID:     value.CallID,
		Name:       value.Name,
		Attempt:    value.Attempt,
		Succeeded:  value.Succeeded,
		OccurredAt: value.At,
	}
	switch value.Type {
	case activityevents.EventStarted:
		tool.State = engine.ToolActivityStarted
		tool.ArgumentsPreview = value.Arguments
	case activityevents.EventOutput:
		// Raw output chunks can split a credential pattern across adjacent
		// events. The terminal UI keeps its legacy chunk stream; the sidecar
		// contract receives a redacted bounded snapshot at execution_finished.
		return engine.Event{}, false
	case activityevents.EventExecutionFinished:
		tool.Output, tool.OutputBytes, tool.OutputTruncated = activityevents.FormatOutputPreview(
			value.Output,
			maxToolOutputPreviewBytes,
		)
		tool.State = engine.ToolActivityExecutionFinished
		tool.Error = activityevents.FormatText(value.Error)
	case activityevents.EventCompleted:
		tool.State = engine.ToolActivityCompleted
		tool.ResultPreview = value.Result
		tool.Succeeded = true
	case activityevents.EventFailed:
		tool.State = engine.ToolActivityFailed
		tool.Error = activityevents.FormatText(value.Error)
		tool.Succeeded = false
	case activityevents.EventSuspended:
		tool.State = engine.ToolActivitySuspended
		tool.ResultPreview = value.Result
	default:
		return engine.Event{}, false
	}
	return engine.Event{Type: engine.EventToolActivity, Tool: tool}, true
}

type agentOperationReconciler struct {
	agent    agentRuntime
	sessions *session.Store
}

const noSelectableCheckpointReason = "The durable session journal is append-only; restoring to an earlier named checkpoint is not supported."

func recoveryFrontierFromAgentDetails(details coderagent.RecoveryDetails) *engine.RecoveryFrontier {
	if !details.SnapshotAvailable {
		return nil
	}
	return &engine.RecoveryFrontier{
		JournalCursor:                details.JournalCursor,
		SessionState:                 details.SessionState,
		RunID:                        details.RunID,
		PendingInputCount:            details.PendingInputCount,
		SuspensionID:                 details.SuspensionID,
		SuspensionKind:               details.SuspensionKind,
		CheckpointSelectionSupported: false,
		CheckpointSelectionReason:    noSelectableCheckpointReason,
	}
}

func (x agentOperationReconciler) ReconcileOperation(
	ctx context.Context,
	operation engine.Operation,
) (engine.OperationReconciliation, error) {
	ctx = session.WithID(ctx, operation.SessionID)
	conversationID, history, loadErr := conversationForSession(x.sessions, operation.SessionID)
	if loadErr != nil {
		return engine.OperationReconciliation{
			State:    engine.RecoveryStateNeedsAttention,
			Warnings: []string{"The previous session checkpoint could not be loaded; inspect the session before continuing."},
		}, nil
	}
	details, uncertainTools, err := x.agent.RecoverSessionDetails(ctx, conversationID, history)
	frontier := recoveryFrontierFromAgentDetails(details)
	if err != nil {
		if ctx.Err() != nil {
			return engine.OperationReconciliation{}, ctx.Err()
		}
		return engine.OperationReconciliation{
			State:    engine.RecoveryStateNeedsAttention,
			Warnings: []string{"The previous execution checkpoint could not be reconciled; inspect the session before continuing."},
			Frontier: frontier,
		}, nil
	}
	if len(uncertainTools) > 0 {
		return engine.OperationReconciliation{
			State:              engine.RecoveryStateRecovered,
			UncertainToolNames: append([]string(nil), uncertainTools...),
			Warnings: []string{
				"Indeterminate tool outcomes were recorded as unknown; inspect their side effects before assuming success or failure: " + strings.Join(uncertainTools, ", "),
			},
			Frontier: frontier,
		}, nil
	}
	return engine.OperationReconciliation{State: engine.RecoveryStateClean, Frontier: frontier}, nil
}
