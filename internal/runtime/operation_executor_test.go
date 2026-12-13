package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	agentic "github.com/regularkevvv/agentic"

	activityevents "github.com/ubpat16/coder/internal/activity"
	coderagent "github.com/ubpat16/coder/internal/agent"
	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/session"
)

type fakeAgentRuntime struct {
	stream                *agentic.StreamResult
	runErr                error
	uncertain             []string
	recoverErr            error
	recoveryDetails       coderagent.RecoveryDetails
	runCalls              int
	recoverCalls          int
	runConversationID     string
	runHistory            []agentic.Message
	recoverConversationID string
	recoverHistory        []agentic.Message
	closedConversationID  string
	beforeRun             func()
	snapshotHistory       []byte
	snapshotDetails       coderagent.RecoveryDetails
	snapshotErr           error
}

func (f *fakeAgentRuntime) RunStream(_ context.Context, conversationID, _ string, history []agentic.Message) (*agentic.StreamResult, []string, error) {
	f.runCalls++
	f.runConversationID = conversationID
	f.runHistory = append([]agentic.Message(nil), history...)
	if f.beforeRun != nil {
		f.beforeRun()
	}
	return f.stream, append([]string(nil), f.uncertain...), f.runErr
}

func (f *fakeAgentRuntime) RecoverSession(_ context.Context, conversationID string, history []agentic.Message) ([]agentic.Message, []string, error) {
	f.recoverCalls++
	f.recoverConversationID = conversationID
	f.recoverHistory = append([]agentic.Message(nil), history...)
	return nil, append([]string(nil), f.uncertain...), f.recoverErr
}

func (f *fakeAgentRuntime) RecoverSessionDetails(
	ctx context.Context,
	conversationID string,
	history []agentic.Message,
) (coderagent.RecoveryDetails, []string, error) {
	_, uncertain, err := f.RecoverSession(ctx, conversationID, history)
	return f.recoveryDetails, uncertain, err
}

func (f *fakeAgentRuntime) CloseSession(_ context.Context, conversationID string) error {
	f.closedConversationID = conversationID
	return nil
}

func (f *fakeAgentRuntime) SnapshotSession(
	_ context.Context,
	_ string,
	_ []agentic.Message,
) ([]byte, coderagent.RecoveryDetails, error) {
	return append([]byte(nil), f.snapshotHistory...), f.snapshotDetails, f.snapshotErr
}

func makeAgentStream(events ...agentic.StreamEvent) *agentic.StreamResult {
	ch := make(chan agentic.StreamEvent, len(events))
	for _, event := range events {
		ch <- event
	}
	close(ch)
	stream := agentic.NewStreamResult(ch)
	stream.SetSnapshot(agentic.ExecutionSnapshot{Status: agentic.ExecutionCompleted})
	return stream
}

func TestAgentOperationExecutorUsesCurrentConversationAndLegacyHistory(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	conversationID, err := store.ResetConversation(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "legacy user turn"),
		agentic.NewTextMessage(agentic.RoleAssistant, "legacy assistant turn"),
	}
	historyData, err := agentic.NewHistory(messages...).SaveJSON()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(sessionID, historyData); err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentRuntime{stream: makeAgentStream()}
	executor := agentOperationExecutor{agent: agent, sessions: store}
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{SessionID: sessionID}, "next prompt", func(engine.Event) {})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}
	if agent.runConversationID != conversationID {
		t.Fatalf("RunStream conversation ID = %q, want current generation %q", agent.runConversationID, conversationID)
	}
	if len(agent.runHistory) != 2 ||
		agent.runHistory[0].GetTextContent() != "legacy user turn" ||
		agent.runHistory[1].GetTextContent() != "legacy assistant turn" {
		t.Fatalf("legacy history forwarded to execution = %#v", agent.runHistory)
	}
}

func TestAgentOperationExecutorMapsStreamEvents(t *testing.T) {
	stream := makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "Hello "},
		agentic.StreamEvent{Type: agentic.StreamEventThinkingDelta, Delta: "Checking the project"},
		agentic.StreamEvent{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-1", Name: "read_file"}},
		agentic.StreamEvent{Type: agentic.StreamEventToolCallDelta, ToolCallID: "call-1", Delta: `{"api_key":"must-not-forward"}`},
		agentic.StreamEvent{Type: agentic.StreamEventToolResult, ToolCallID: "call-1", Delta: "result=password=must-not-leak"},
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "world"},
		agentic.StreamEvent{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
	)
	agent := &fakeAgentRuntime{stream: stream, uncertain: []string{"run_command"}}
	executor := agentOperationExecutor{agent: agent}
	var events []engine.Event
	result, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_1", SessionID: "0123456789abcdef01234567",
	}, "prompt", func(event engine.Event) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}
	if result.FinalMessage != "world" {
		t.Fatalf("FinalMessage = %q, want %q", result.FinalMessage, "world")
	}
	if len(result.Warnings) != 1 || result.Warnings[0] != "run_command" {
		t.Fatalf("Warnings = %#v", result.Warnings)
	}
	if agent.runCalls != 1 {
		t.Fatalf("RunStream calls = %d, want 1", agent.runCalls)
	}
	wantTypes := []engine.EventType{
		engine.EventThinkingDelta,
		engine.EventNarrationDelta,
		engine.EventToolActivity,
		engine.EventToolResultCommitted,
		engine.EventAssistantDelta,
		engine.EventExecutionProgress,
	}
	if len(events) != len(wantTypes) {
		t.Fatalf("emitted %d events, want %d", len(events), len(wantTypes))
	}
	for i, want := range wantTypes {
		if events[i].Type != want {
			t.Errorf("event[%d].Type = %q, want %q", i, events[i].Type, want)
		}
	}
	if events[0].Text == nil || events[0].Text.Channel != engine.TextChannelThinking {
		t.Fatal("provider thinking delta was not mapped to thinking channel")
	}
	if events[1].Text == nil || events[1].Text.Channel != engine.TextChannelNarration ||
		events[1].Text.Text != "Hello" {
		t.Fatalf("narration event = %#v, want the pre-tool text as a separate narration block", events[1].Text)
	}
	if events[2].Tool == nil || events[2].Tool.State != engine.ToolActivityPlanned ||
		events[2].Tool.CallID != "call-1" || events[2].Tool.Name != "read_file" {
		t.Fatalf("tool start event = %#v", events[2].Tool)
	}
	if events[3].Tool == nil || events[3].Tool.State != engine.ToolActivityResultCommitted ||
		events[3].Tool.CallID != "call-1" ||
		events[3].Tool.OutputTruncated ||
		strings.Contains(events[3].Tool.ResultPreview, "must-not-leak") ||
		!strings.Contains(events[3].Tool.ResultPreview, "[REDACTED]") {
		t.Fatalf("tool result event = %#v", events[3].Tool)
	}
	if events[4].Text == nil || events[4].Text.Channel != engine.TextChannelAssistant ||
		events[4].Text.Text != "world" {
		t.Fatalf("final assistant event = %#v", events[4].Text)
	}
	if events[5].Progress == nil || events[5].Progress.Phase != engine.ProgressRunCompleted ||
		events[5].Progress.FinishReason != string(agentic.FinishReasonStop) {
		t.Fatalf("completion progress = %#v", events[5].Progress)
	}
}

func TestAgentOperationExecutorEmitsEachNarrationRoundSeparately(t *testing.T) {
	stream := makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "Inspecting the workspace. "},
		agentic.StreamEvent{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-1", Name: "list_files"}},
		agentic.StreamEvent{Type: agentic.StreamEventToolResult, ToolCallID: "call-1", Delta: "file list"},
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "Now checking the implementation. "},
		agentic.StreamEvent{Type: agentic.StreamEventToolCallStart, ToolUse: &agentic.ToolUse{ID: "call-2", Name: "read_file"}},
		agentic.StreamEvent{Type: agentic.StreamEventToolResult, ToolCallID: "call-2", Delta: "source"},
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "The issue is fixed."},
		agentic.StreamEvent{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
	)
	executor := agentOperationExecutor{agent: &fakeAgentRuntime{stream: stream}}
	var events []engine.Event
	result, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_narration", SessionID: "0123456789abcdef01234567",
	}, "debug the issue", func(event engine.Event) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}

	var narrations []string
	var finalMessages []string
	for _, event := range events {
		switch event.Type {
		case engine.EventNarrationDelta:
			if event.Text == nil || event.Text.Channel != engine.TextChannelNarration {
				t.Fatalf("narration event has invalid text channel: %#v", event.Text)
			}
			narrations = append(narrations, event.Text.Text)
		case engine.EventAssistantDelta:
			if event.Text == nil || event.Text.Channel != engine.TextChannelAssistant {
				t.Fatalf("assistant event has invalid text channel: %#v", event.Text)
			}
			finalMessages = append(finalMessages, event.Text.Text)
		}
	}
	if len(narrations) != 2 || narrations[0] != "Inspecting the workspace." ||
		narrations[1] != "Now checking the implementation." {
		t.Fatalf("narration rounds = %#v", narrations)
	}
	if len(finalMessages) != 1 || finalMessages[0] != "The issue is fixed." {
		t.Fatalf("final assistant messages = %#v", finalMessages)
	}
	if result.FinalMessage != "The issue is fixed." {
		t.Fatalf("FinalMessage = %q", result.FinalMessage)
	}
}

func TestEmitAssistantTextKeepsChunksBoundedAndUTF8Safe(t *testing.T) {
	want := strings.Repeat("界", maxAssistantTextEventBytes/3+7) + " end"
	var chunks []string
	emitAssistantText(want, func(event engine.Event) {
		if event.Type != engine.EventAssistantDelta || event.Text == nil ||
			event.Text.Channel != engine.TextChannelAssistant {
			t.Fatalf("assistant chunk event = %#v", event)
		}
		chunks = append(chunks, event.Text.Text)
	})

	if len(chunks) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(chunks))
	}
	for index, chunk := range chunks {
		if len(chunk) > maxAssistantTextEventBytes {
			t.Errorf("chunk[%d] has %d bytes, limit %d", index, len(chunk), maxAssistantTextEventBytes)
		}
		if !utf8.ValidString(chunk) {
			t.Errorf("chunk[%d] is not valid UTF-8", index)
		}
	}
	if got := strings.Join(chunks, ""); got != want {
		t.Fatalf("joined chunks differ from original text")
	}
}

func TestAgentOperationExecutorPropagatesStreamAndRunErrors(t *testing.T) {
	streamErr := errors.New("provider stream failed")
	agent := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "partial"},
		agentic.StreamEvent{Type: agentic.StreamEventError, Error: streamErr},
	)}
	executor := agentOperationExecutor{agent: agent}
	var failedEvents []engine.Event
	_, err := executor.ExecuteOperation(context.Background(), engine.Operation{SessionID: "0123456789abcdef01234567"}, "prompt", func(event engine.Event) {
		failedEvents = append(failedEvents, event)
	})
	if !errors.Is(err, streamErr) {
		t.Fatalf("stream error = %v, want wrapped %v", err, streamErr)
	}
	narrationCount, assistantCount := 0, 0
	for _, event := range failedEvents {
		switch event.Type {
		case engine.EventNarrationDelta:
			narrationCount++
			if event.Text == nil || event.Text.Channel != engine.TextChannelNarration ||
				event.Text.Text != "partial" {
				t.Fatalf("failed narration event = %#v", event.Text)
			}
		case engine.EventAssistantDelta:
			assistantCount++
		}
	}
	if narrationCount != 1 || assistantCount != 0 {
		t.Fatalf("failed partial output must remain narration, events = %#v", failedEvents)
	}

	runErr := errors.New("preflight failed")
	agent = &fakeAgentRuntime{runErr: runErr}
	executor = agentOperationExecutor{agent: agent}
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{SessionID: "0123456789abcdef01234567"}, "prompt", func(engine.Event) {})
	if !errors.Is(err, runErr) {
		t.Fatalf("RunStream error = %v, want %v", err, runErr)
	}
}

func TestAgentOperationExecutorRejectsInvalidStream(t *testing.T) {
	agent := &fakeAgentRuntime{stream: nil}
	executor := agentOperationExecutor{agent: agent}
	if _, err := executor.ExecuteOperation(context.Background(), engine.Operation{}, "prompt", func(engine.Event) {}); err == nil {
		t.Fatal("nil stream must be rejected")
	}
}

func TestAgentOperationReconcilerMapsOutcomes(t *testing.T) {
	tests := []struct {
		name        string
		uncertain   []string
		recoverErr  error
		wantState   engine.RecoveryState
		wantWarning bool
	}{
		{name: "clean", wantState: engine.RecoveryStateClean},
		{name: "recovered uncertain tools", uncertain: []string{"run_command"}, wantState: engine.RecoveryStateRecovered, wantWarning: true},
		{name: "unavailable recovery", recoverErr: errors.New("journal unavailable"), wantState: engine.RecoveryStateNeedsAttention, wantWarning: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			agent := &fakeAgentRuntime{uncertain: test.uncertain, recoverErr: test.recoverErr}
			reconciler := agentOperationReconciler{agent: agent}
			result, err := reconciler.ReconcileOperation(context.Background(), engine.Operation{
				ID: "op_1", SessionID: "0123456789abcdef01234567",
			})
			if err != nil {
				t.Fatalf("ReconcileOperation() error = %v", err)
			}
			if result.State != test.wantState {
				t.Fatalf("State = %q, want %q", result.State, test.wantState)
			}
			if test.wantWarning && len(result.Warnings) == 0 {
				t.Fatal("expected recovery warning")
			}
			if agent.recoverCalls != 1 {
				t.Fatalf("RecoverSession calls = %d, want 1", agent.recoverCalls)
			}
		})
	}
}

func TestAgentOperationReconcilerPropagatesContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agent := &fakeAgentRuntime{recoverErr: context.Canceled}
	reconciler := agentOperationReconciler{agent: agent}
	_, err := reconciler.ReconcileOperation(ctx, engine.Operation{SessionID: "0123456789abcdef01234567"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ReconcileOperation() error = %v, want context cancellation", err)
	}
}

func TestAgentRuntimeHolderUsesCurrentEngineAfterModelSwitch(t *testing.T) {
	holder := &agentRuntimeHolder{}
	first := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "first"},
	)}
	second := &fakeAgentRuntime{stream: makeAgentStream(
		agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: "second"},
	)}
	holder.Set(first)
	executor := agentOperationExecutor{agent: holder}

	firstResult, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		SessionID: "0123456789abcdef01234567",
	}, "prompt one", func(engine.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if firstResult.FinalMessage != "first" || first.runCalls != 1 {
		t.Fatalf("first engine result/calls = %q/%d", firstResult.FinalMessage, first.runCalls)
	}

	holder.Set(second)
	secondResult, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		SessionID: "0123456789abcdef01234567",
	}, "prompt two", func(engine.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if secondResult.FinalMessage != "second" || second.runCalls != 1 {
		t.Fatalf("second engine result/calls = %q/%d", secondResult.FinalMessage, second.runCalls)
	}
	if first.runCalls != 1 {
		t.Fatalf("old engine received %d calls after replacement", first.runCalls)
	}

	if _, _, err := holder.RecoverSession(context.Background(), "0123456789abcdef01234567", nil); err != nil {
		t.Fatal(err)
	}
	if second.recoverCalls != 1 || first.recoverCalls != 0 {
		t.Fatalf("recovery calls old/new = %d/%d, want 0/1", first.recoverCalls, second.recoverCalls)
	}
}

func TestAgentOperationExecutorMapsToolActivityAndPlanEvents(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	broker := activityevents.NewBroker()
	largeOutput := "password=hidden " + strings.Repeat("界", 7000)
	agent := &fakeAgentRuntime{
		stream: makeAgentStream(
			agentic.StreamEvent{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop},
		),
		beforeRun: func() {
			broker.Publish(context.Background(), activityevents.Event{
				Type: activityevents.EventStarted, SessionID: sessionID, CallID: "command-1",
				Name: "run_command", Attempt: 2, Arguments: `{"command":"go test ./..."}`,
			})
			broker.Publish(context.Background(), activityevents.Event{
				Type: activityevents.EventOutput, SessionID: sessionID, CallID: "command-1",
				Name: "run_command", Output: largeOutput,
			})
			broker.Publish(context.Background(), activityevents.Event{
				Type: activityevents.EventExecutionFinished, SessionID: sessionID, CallID: "command-1",
				Name: "run_command", Output: largeOutput, Succeeded: true,
			})
			broker.Publish(context.Background(), activityevents.Event{
				Type: activityevents.EventCompleted, SessionID: sessionID, CallID: "command-1",
				Name: "run_command", Result: `{"succeeded":true}`, Succeeded: true,
			})
			_, createErr := store.CreatePlan(sessionID, session.Plan{
				Title: "Implementation", Objective: "Complete the task",
				Tasks: []session.PlanTask{{Title: "Add the engine event mapping"}},
			})
			if createErr != nil {
				t.Errorf("CreatePlan() error = %v", createErr)
			}
		},
	}
	executor := agentOperationExecutor{agent: agent, activity: broker, sessions: store}
	var events []engine.Event
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_events", SessionID: sessionID,
	}, "prompt", func(event engine.Event) {
		events = append(events, event)
	})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}

	var planFound, startedFound, outputFound, executionFinishedFound, completedFound bool
	for _, event := range events {
		switch {
		case event.Type == engine.EventPlanUpdated:
			planFound = event.Plan != nil && event.Plan.SessionID == sessionID && event.Plan.Revision == 1
		case event.Type == engine.EventToolActivity && event.Tool != nil && event.Tool.State == engine.ToolActivityStarted:
			startedFound = event.Tool.CallID == "command-1" && event.Tool.Attempt == 2 &&
				strings.Contains(event.Tool.ArgumentsPreview, "go test")
		case event.Type == engine.EventToolActivity && event.Tool != nil &&
			event.Tool.State == engine.ToolActivityExecutionFinished:
			outputFound = event.Tool.OutputTruncated && event.Tool.OutputBytes > maxToolOutputPreviewBytes &&
				!strings.Contains(event.Tool.Output, "hidden")
			executionFinishedFound = event.Tool.Succeeded && strings.Contains(event.Tool.Output, "[truncated]")
		case event.Type == engine.EventToolActivity && event.Tool != nil &&
			event.Tool.State == engine.ToolActivityCompleted && event.Tool.ResultPreview != "":
			completedFound = event.Tool.CallID == "command-1"
		}
	}
	for name, found := range map[string]bool{
		"plan update":                planFound,
		"tool started":               startedFound,
		"bounded tool output":        outputFound,
		"command execution finished": executionFinishedFound,
		"tool result":                completedFound,
	} {
		if !found {
			t.Errorf("missing mapped %s event", name)
		}
	}
}

func TestAgentStreamMapperIgnoresUnknownAndRawArgumentEvents(t *testing.T) {
	toolNames := make(map[string]string)
	rawArguments := `{"password":"do-not-forward"}`
	argumentEvent, mapped, err := mapAgentStreamEvent(agentic.StreamEvent{
		Type: agentic.StreamEventToolCallDelta, ToolCallID: "call-1", Delta: rawArguments,
	}, toolNames)
	if err != nil || mapped || argumentEvent.Type != "" {
		t.Fatalf("raw argument event mapping = %#v, mapped=%v, err=%v", argumentEvent, mapped, err)
	}
	unknown, mapped, err := mapAgentStreamEvent(agentic.StreamEvent{
		Type: agentic.StreamEventType(255),
	}, toolNames)
	if err != nil || mapped || unknown.Type != "" {
		t.Fatalf("unknown event mapping = %#v, mapped=%v, err=%v", unknown, mapped, err)
	}
}

func TestMapPlanEventReloadsCurrentDurableSnapshot(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreatePlan(sessionID, session.Plan{
		Title:     "Initial title",
		Objective: "A stable objective",
		Tasks:     []session.PlanTask{{Title: "Implement"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	updated, err := store.UpdatePlan(sessionID, func(plan *session.Plan) error {
		plan.Title = "Current title"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A buffered PlanEvent may be coalesced or stale. The adapter must reload
	// both durable documents instead of forwarding the notification's fields.
	event, ok := mapPlanEvent(store, session.PlanEvent{
		SessionID: sessionID,
		Revision:  created.Revision,
		Status:    created.Status,
	})
	if !ok || event.Type != engine.EventPlanUpdated || event.Plan == nil {
		t.Fatalf("mapped event = %#v, ok=%v", event, ok)
	}
	if event.Plan.Revision != updated.Revision || event.Plan.Status != string(updated.Status) {
		t.Fatalf("plan snapshot = %#v, want revision %d status %s",
			event.Plan, updated.Revision, updated.Status)
	}
}

func TestSafeToolOutputStreamEventsAreRedactedAndBounded(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	broker := activityevents.NewBroker()
	secret := "password=split-secret-value"
	agent := &fakeAgentRuntime{
		stream: makeAgentStream(agentic.StreamEvent{Type: agentic.StreamEventDone, FinishReason: agentic.FinishReasonStop}),
		beforeRun: func() {
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventStarted, SessionID: sessionID, CallID: "call-other", Name: "read_file", Attempt: 1})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventOutput, SessionID: sessionID, CallID: "call-other", Output: "This output must not be forwarded.\n"})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventExecutionFinished, SessionID: sessionID, CallID: "call-other", Name: "read_file"})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventStarted, SessionID: sessionID, CallID: "call-output", Name: "run_command", Attempt: 1})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventOutput, SessionID: sessionID, CallID: "call-output", Output: secret[:len(secret)-5]})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventOutput, SessionID: sessionID, CallID: "call-output", Output: secret[len(secret)-5:] + "\n"})
			broker.Publish(context.Background(), activityevents.Event{Type: activityevents.EventExecutionFinished, SessionID: sessionID, CallID: "call-output", Name: "run_command"})
		},
	}
	var events []engine.Event
	_, err = (agentOperationExecutor{agent: agent, activity: broker, sessions: store}).ExecuteOperation(
		context.Background(), engine.Operation{ID: "op_output", SessionID: sessionID}, "prompt",
		func(event engine.Event) { events = append(events, event) },
	)
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}
	var output strings.Builder
	for _, event := range events {
		if event.Type == engine.EventToolOutputDelta && event.ToolOutput != nil {
			output.WriteString(event.ToolOutput.Text)
			if event.ToolOutput.Name != "run_command" || event.ToolOutput.CallID != "call-output" {
				t.Fatalf("output correlation = %#v", event.ToolOutput)
			}
		}
	}
	if strings.Contains(output.String(), "split-secret-value") || !strings.Contains(output.String(), "[REDACTED]") {
		t.Fatalf("streamed output = %q", output.String())
	}
}

func TestMapActivityEventCoalescesRawOutputUntilExecutionFinished(t *testing.T) {
	rawChunk := "password=split-sec"
	if event, mapped := mapActivityEvent(activityevents.Event{
		Type: activityevents.EventOutput, SessionID: "0123456789abcdef01234567",
		CallID: "call-1", Output: rawChunk,
	}); mapped || event.Type != "" {
		t.Fatalf("raw output chunk was mapped before completion: %#v", event)
	}

	event, mapped := mapActivityEvent(activityevents.Event{
		Type: activityevents.EventExecutionFinished, SessionID: "0123456789abcdef01234567",
		CallID: "call-1", Output: rawChunk + "ret-value", Succeeded: true,
	})
	if !mapped || event.Type != engine.EventToolActivity || event.Tool == nil {
		t.Fatalf("execution-finished event = %#v, mapped=%v", event, mapped)
	}
	if strings.Contains(event.Tool.Output, "split-sec") || strings.Contains(event.Tool.Output, "ret-value") ||
		!strings.Contains(event.Tool.Output, "[REDACTED]") {
		t.Fatalf("execution output preview leaked a chunk-split secret: %q", event.Tool.Output)
	}
	if event.Tool.State != engine.ToolActivityExecutionFinished || !event.Tool.Succeeded {
		t.Fatalf("execution result = %#v", event.Tool)
	}
}

func TestMapActivityGapIsExplicit(t *testing.T) {
	event, mapped := mapActivityEvent(activityevents.Event{
		Type: activityevents.EventGap, SessionID: "0123456789abcdef01234567",
	})
	if !mapped || event.Type != engine.EventObservationGap || event.Progress == nil ||
		event.Progress.Phase != engine.ProgressActivityGap {
		t.Fatalf("activity gap event = %#v, mapped=%v", event, mapped)
	}
}

func TestAgentOperationReconcilerReturnsSafeFrontierMetadata(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentRuntime{
		uncertain: []string{"run_command"},
		recoveryDetails: coderagent.RecoveryDetails{
			SnapshotAvailable: true, JournalCursor: 91, SessionState: "idle",
			RunID: "run-91", PendingInputCount: 1,
		},
	}
	reconciler := agentOperationReconciler{agent: agent, sessions: store}
	result, err := reconciler.ReconcileOperation(context.Background(), engine.Operation{SessionID: sessionID})
	if err != nil {
		t.Fatalf("ReconcileOperation() error = %v", err)
	}
	if result.State != engine.RecoveryStateRecovered || result.Frontier == nil {
		t.Fatalf("reconciliation result = %#v", result)
	}
	if result.Frontier.JournalCursor != 91 || result.Frontier.RunID != "run-91" ||
		result.Frontier.PendingInputCount != 1 || result.Frontier.CheckpointSelectionSupported {
		t.Fatalf("frontier metadata = %#v", result.Frontier)
	}
	if result.Frontier.CheckpointSelectionReason == "" {
		t.Fatal("frontier does not explain why checkpoint selection is unavailable")
	}
}

func TestAgentOperationExecutorPersistsConversationCheckpointAfterSuccess(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentRuntime{
		stream: makeAgentStream(agentic.StreamEvent{
			Type:  agentic.StreamEventTextDelta,
			Delta: "Completed response",
		}),
		snapshotHistory: []byte(`{"messages":[{"role":"user","content":"first"}]}`),
		snapshotDetails: coderagent.RecoveryDetails{
			SnapshotAvailable: true,
			JournalCursor:     77,
			MessageCount:      2,
			SessionState:      "idle",
		},
	}
	executor := agentOperationExecutor{agent: agent, sessions: store}
	result, err := executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_checkpoint_1", SessionID: sessionID,
	}, "Inspect the project", func(engine.Event) {})
	if err != nil {
		t.Fatalf("ExecuteOperation() error = %v", err)
	}
	if result.FinalMessage != "Completed response" {
		t.Fatalf("final message = %q", result.FinalMessage)
	}

	transcript, err := store.LoadTranscript(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 2 ||
		transcript.Records[0].Type != "user" ||
		transcript.Records[0].Content != "Inspect the project" ||
		transcript.Records[1].Type != "assistant" ||
		transcript.Records[1].Content != "Completed response" {
		t.Fatalf("persisted transcript = %#v", transcript.Records)
	}

	checkpoints, err := store.ListCheckpoints(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoint count = %d, want 1", len(checkpoints))
	}
	if checkpoints[0].OperationID != "op_checkpoint_1" ||
		checkpoints[0].JournalCursor != 77 ||
		checkpoints[0].MessageCount != 2 ||
		checkpoints[0].TranscriptMessages != 2 {
		t.Fatalf("checkpoint summary = %#v", checkpoints[0])
	}
	loaded, err := store.LoadCheckpoint(sessionID, checkpoints[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if string(loaded.History) != string(agent.snapshotHistory) ||
		loaded.Transcript.Records[1].Content != "Completed response" {
		t.Fatalf("saved checkpoint snapshot = %#v", loaded)
	}
}

func TestAgentOperationExecutorDoesNotCheckpointFailedTurns(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentRuntime{
		stream: makeAgentStream(agentic.StreamEvent{
			Type: agentic.StreamEventTextDelta, Delta: "partial",
		}),
		snapshotHistory: []byte(`{"messages":[]}`),
		snapshotDetails: coderagent.RecoveryDetails{SnapshotAvailable: true, SessionState: "idle"},
	}
	// Stream snapshot failure prevents checkpoint creation even if the stream
	// emitted partial assistant text.
	agent.stream.SetSnapshot(agentic.ExecutionSnapshot{Status: agentic.ExecutionFailed})
	executor := agentOperationExecutor{agent: agent, sessions: store}
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op_checkpoint_failed", SessionID: sessionID,
	}, "A request that fails", func(engine.Event) {})
	if err == nil {
		t.Fatal("expected failed stream to return an error")
	}
	checkpoints, err := store.ListCheckpoints(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoints) != 0 {
		t.Fatalf("failed turn created %d checkpoints", len(checkpoints))
	}
}

func TestAgentOperationExecutorRetryDoesNotDuplicateUserTranscript(t *testing.T) {
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/model")
	if err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgentRuntime{
		stream: makeAgentStream(agentic.StreamEvent{
			Type:  agentic.StreamEventTextDelta,
			Delta: "partial output",
		}),
		snapshotHistory: []byte(`{"messages":[]}`),
		snapshotDetails: coderagent.RecoveryDetails{SnapshotAvailable: true, SessionState: "idle"},
	}
	agent.stream.SetSnapshot(agentic.ExecutionSnapshot{Status: agentic.ExecutionFailed})
	executor := agentOperationExecutor{agent: agent, sessions: store}
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op-first", SessionID: sessionID,
	}, "Read dashboard API contract", func(engine.Event) {})
	if err == nil {
		t.Fatal("first execution should fail")
	}

	agent.stream = makeAgentStream(agentic.StreamEvent{
		Type:  agentic.StreamEventTextDelta,
		Delta: "The contract defines the dashboard endpoints.",
	})
	_, err = executor.ExecuteOperation(context.Background(), engine.Operation{
		ID: "op-retry", SessionID: sessionID, RetryOfOperationID: "op-first",
	}, "Read dashboard API contract", func(engine.Event) {})
	if err != nil {
		t.Fatalf("retry execution error = %v", err)
	}

	transcript, err := store.LoadTranscript(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 2 ||
		transcript.Records[0].Type != "user" ||
		transcript.Records[0].Content != "Read dashboard API contract" ||
		transcript.Records[1].Type != "assistant" ||
		transcript.Records[1].Content != "The contract defines the dashboard endpoints." {
		t.Fatalf("retry transcript = %#v, want one original user message and one successful assistant response", transcript.Records)
	}
}
