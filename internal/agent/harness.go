package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agentic "github.com/regularkevvv/agentic"
	"github.com/regularkevvv/agentic/harness"
	"github.com/regularkevvv/agentic/harness/contextpolicy"
	harnessrepair "github.com/regularkevvv/agentic/harness/repair"
	harnessstore "github.com/regularkevvv/agentic/harness/store"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/model"
	"github.com/ubpat16/coder/internal/observability"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/toolbudget"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const (
	indeterminateSuspensionKind = "harness.recovery.indeterminate"
	observationBufferSize       = 128
	maxContextSummaryBytes      = 8 * 1024
)

type sessionIDGenerator struct {
	mu       sync.Mutex
	delegate interface {
		New(string) (string, error)
	}
	next string
}

func (g *sessionIDGenerator) New(prefix string) (string, error) {
	g.mu.Lock()
	if prefix == "sess" && g.next != "" {
		id := g.next
		g.next = ""
		g.mu.Unlock()
		return id, nil
	}
	g.mu.Unlock()
	return g.delegate.New(prefix)
}

func (g *sessionIDGenerator) useNextSessionID(id string) {
	g.mu.Lock()
	g.next = id
	g.mu.Unlock()
}

type indeterminateCall struct {
	ID    string                     `json:"id"`
	Name  string                     `json:"name"`
	State harnessrepair.PendingState `json:"state"`
}

type indeterminatePayload struct {
	Version int                 `json:"version"`
	Calls   []indeterminateCall `json:"calls"`
}

func newEngine(runner *agentic.Agent, llm agentic.Model, cfg config.Config, workspaceRoot, harnessDirectory string, telemetry *observability.Provider) (*Engine, error) {
	if strings.TrimSpace(harnessDirectory) == "" {
		return nil, fmt.Errorf("Agentic harness directory is required")
	}
	harnessDirectory, err := filepath.Abs(harnessDirectory)
	if err != nil {
		return nil, fmt.Errorf("resolve Agentic harness directory: %w", err)
	}

	counter := contextpolicy.TokenCounterFunc(func(_ context.Context, data []byte) (int, error) {
		return max(1, len(data)/4), nil
	})
	// Keep Coder's independently configured history cap inside the model's
	// available input budget (total context minus reserved output tokens).
	contextBudget := min(cfg.Limits.HistoryTokenBudget, cfg.Model.InputTokenBudget())
	assembly, err := harness.AssembleDefault(harness.DefaultConfig{
		WorkspaceRoot:        workspaceRoot,
		SessionDir:           harnessDirectory,
		ContextWindowTokens:  contextBudget,
		TokenCounter:         counter,
		RecentMessages:       cfg.Limits.SummaryAfterMessages,
		DisableArtifactSpill: true,
		ModelStreaming:       true,
	})
	if err != nil {
		return nil, fmt.Errorf("assemble durable Agentic runtime: %w", err)
	}

	summarizer, err := contextpolicy.NewModelSummarizer(llm, "Summarize this coding-agent conversation for continuation. Preserve concrete facts, user requirements, decisions, file paths, completed work, tool outcomes, unresolved tasks, and important constraints. Clearly distinguish confirmed results from assumptions. Do not invent outcomes.")
	if err != nil {
		return nil, fmt.Errorf("configure context summarizer: %w", err)
	}
	compactor, err := contextpolicy.NewLLMSummaryCompactor(summarizer, maxContextSummaryBytes)
	if err != nil {
		return nil, fmt.Errorf("configure context compactor: %w", err)
	}
	contextCapability := harness.CapabilityFunc{
		Name: "coder-context-policy",
		Apply: func(registry *harness.Registry) error {
			return registry.ConfigureContext(contextpolicy.Config{
				ContextWindowTokens: contextBudget,
				TriggerPercent:      cfg.Limits.HistoryCompactionTriggerPercent,
				TargetPercent:       cfg.Limits.HistoryCompactionTargetPercent,
				RecentMessages:      cfg.Limits.SummaryAfterMessages,
				Counter:             counter,
			}, compactor)
		},
	}

	ids := &sessionIDGenerator{delegate: assembly.Runtime.IDs}
	assembly.Runtime.IDs = ids
	runtime, err := harness.New(runner,
		harness.WithRuntime(assembly.Runtime),
		harness.WithCapabilities(contextCapability),
	).Build()
	if err != nil {
		return nil, fmt.Errorf("build durable Agentic harness: %w", err)
	}

	return &Engine{
		modelConfig:  cfg.Model,
		maxToolCalls: cfg.Agent.MaxToolCalls,
		harness:      runtime,
		harnessIDs:   ids,
		sessions:     make(map[string]*harness.Session[string]),
		telemetry:    telemetry,
	}, nil
}

// RunStream executes a prompt inside its durable session and exposes the
// harness's typed observations through Coder's existing streaming interface.
func (e *Engine) RunStream(ctx context.Context, conversationID, prompt string, legacyHistory []agentic.Message) (*agentic.StreamResult, []string, error) {
	if _, ok := session.IDFromContext(ctx); !ok {
		ctx = session.WithID(ctx, conversationID)
	}
	ctx, _ = withCompletionState(ctx)
	preflightCtx, preflightSpan := e.telemetry.StartSpan(ctx, "coder.model.preflight")
	preflightErr := model.Preflight(preflightCtx, e.modelConfig)
	if preflightErr != nil {
		preflightSpan.SetAttributes(attribute.String("coder.outcome", "failed"))
		preflightSpan.SetStatus(codes.Error, "model preflight failed")
		preflightSpan.End()
		return nil, nil, preflightErr
	}
	preflightSpan.SetAttributes(attribute.String("coder.outcome", "completed"))
	preflightSpan.End()

	session, snapshot, uncertainTools, err := e.recoverSession(ctx, conversationID, legacyHistory)
	if err != nil {
		return nil, uncertainTools, err
	}
	if snapshot.State != harness.SessionIdle {
		return nil, uncertainTools, fmt.Errorf("Agentic session is not ready for a prompt (state: %s)", snapshot.State)
	}
	return e.runStream(ctx, session, prompt, snapshot.Cursor), uncertainTools, nil
}

// getSession prefers the durable harness journal. A session without a harness
// journal is a legacy Coder session; its last known-good Agentic history is
// imported exactly once when the harness journal is first created.
func (e *Engine) getSession(ctx context.Context, id string, legacyHistory []agentic.Message) (*harness.Session[string], error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if current := e.sessions[id]; current != nil {
		state := current.State()
		if state != harness.SessionClosed && state != harness.SessionFaulted {
			return current, nil
		}
		delete(e.sessions, id)
	}

	resumed, err := e.harness.ResumeSession(ctx, id)
	if err == nil {
		e.sessions[id] = resumed
		return resumed, nil
	}
	if !errors.Is(err, harnessstore.ErrSessionNotFound) {
		return nil, fmt.Errorf("open Agentic session %q: %w", id, err)
	}

	e.harnessIDs.useNextSessionID(id)
	options := make([]harness.SessionOption, 0, 1)
	if len(legacyHistory) > 0 {
		options = append(options, harness.WithInitialHistory(legacyHistory...))
	}
	created, err := e.harness.NewSession(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("create Agentic session %q: %w", id, err)
	}
	if created.ID() != id {
		_ = created.Close(context.Background())
		return nil, fmt.Errorf("Agentic session ID mismatch: got %q, want %q", created.ID(), id)
	}
	e.sessions[id] = created
	return created, nil
}

// CloseSession releases an Agentic conversation journal before Coder switches
// conversation generations, logical sessions, or model engines. The durable
// journal remains on disk for audit or later recovery.
func (e *Engine) CloseSession(ctx context.Context, conversationID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	session := e.sessions[conversationID]
	if session == nil {
		return nil
	}
	if err := session.Close(ctx); err != nil {
		return fmt.Errorf("close Agentic conversation %q: %w", conversationID, err)
	}
	delete(e.sessions, conversationID)
	return nil
}

// SnapshotSession returns a complete, protocol-valid conversation history
// only when the durable Agentic session is idle at a settled turn boundary.
// The returned JSON is intended for an immutable conversation checkpoint; it
// is not a cursor or a rewind target for the existing append-only journal.
func (e *Engine) SnapshotSession(
	ctx context.Context,
	conversationID string,
	legacyHistory []agentic.Message,
) ([]byte, RecoveryDetails, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := session.IDFromContext(ctx); !ok {
		ctx = session.WithID(ctx, conversationID)
	}
	current, err := e.getSession(ctx, conversationID, legacyHistory)
	if err != nil {
		return nil, RecoveryDetails{}, err
	}
	snapshot, err := e.readSnapshot(ctx, current)
	if err != nil {
		return nil, RecoveryDetails{}, fmt.Errorf("read Agentic checkpoint snapshot: %w", err)
	}
	details := recoveryDetailsFromSnapshot(snapshot)
	if snapshot.State != harness.SessionIdle || len(snapshot.Pending) > 0 || snapshot.Suspension != nil {
		return nil, details, fmt.Errorf("Agentic session is not at a checkpointable idle boundary")
	}
	history, err := agentic.NewHistory(snapshot.Messages...).SaveJSON()
	if err != nil {
		return nil, details, fmt.Errorf("encode Agentic checkpoint history: %w", err)
	}
	return history, details, nil
}

// RecoverSession opens the durable run frontier and returns the authoritative
// protocol transcript. Started tools without a committed result are never
// replayed: each receives an explicit unknown-outcome result before the driver
// is allowed to continue.
func (e *Engine) RecoverSession(ctx context.Context, conversationID string, legacyHistory []agentic.Message) ([]agentic.Message, []string, error) {
	if _, ok := session.IDFromContext(ctx); !ok {
		ctx = session.WithID(ctx, conversationID)
	}
	_, snapshot, uncertainTools, err := e.recoverSession(ctx, conversationID, legacyHistory)
	if err != nil {
		return snapshot.Messages, uncertainTools, err
	}
	return snapshot.Messages, uncertainTools, nil
}

// RecoveryDetails is the bounded, presentation-safe projection of the durable
// Agentic session snapshot. It intentionally excludes messages, queue payloads,
// usage internals, suspension payloads and tool arguments.
type RecoveryDetails struct {
	SnapshotAvailable bool
	JournalCursor     uint64
	SessionState      string
	RunID             string
	MessageCount      int
	PendingInputCount int
	SuspensionID      string
	SuspensionKind    string
}

// RecoverSessionDetails reconciles the durable session using the same rules as
// RecoverSession, then returns only metadata about its resulting journal frontier.
func (e *Engine) RecoverSessionDetails(
	ctx context.Context,
	conversationID string,
	legacyHistory []agentic.Message,
) (RecoveryDetails, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := session.IDFromContext(ctx); !ok {
		ctx = session.WithID(ctx, conversationID)
	}
	_, snapshot, uncertainTools, err := e.recoverSession(ctx, conversationID, legacyHistory)
	return recoveryDetailsFromSnapshot(snapshot), uncertainTools, err
}

func recoveryDetailsFromSnapshot(snapshot harness.Snapshot) RecoveryDetails {
	details := RecoveryDetails{SnapshotAvailable: snapshot.Cursor > 0}
	if !details.SnapshotAvailable {
		return details
	}
	details.JournalCursor = snapshot.Cursor
	details.SessionState = snapshot.State.String()
	details.RunID = safeRecoveryIdentifier(snapshot.RunID)
	details.MessageCount = len(snapshot.Messages)
	details.PendingInputCount = len(snapshot.Pending)
	if snapshot.Suspension != nil {
		details.SuspensionID = safeRecoveryIdentifier(snapshot.Suspension.ID)
		details.SuspensionKind = safeRecoveryIdentifier(snapshot.Suspension.Kind)
	}
	return details
}

func safeRecoveryIdentifier(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 128 {
		return ""
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return ""
		}
	}
	return value
}

func (e *Engine) recoverSession(ctx context.Context, id string, legacyHistory []agentic.Message) (session *harness.Session[string], snapshot harness.Snapshot, uncertainTools []string, err error) {
	started := time.Now()
	ctx, span := e.telemetry.StartSpan(ctx, "coder.session.recovery")
	defer func() {
		outcome := recoveryOutcome(err)
		state := string(snapshot.State)
		span.SetAttributes(
			attribute.String("coder.outcome", outcome),
			attribute.String("coder.session.state", state),
			attribute.Int("coder.session.uncertain_tool_count", len(uncertainTools)),
		)
		if err != nil {
			span.SetStatus(codes.Error, "session recovery failed")
		}
		e.telemetry.RecordRecovery(ctx, outcome, state, time.Since(started))
		span.End()
	}()

	session, err = e.getSession(ctx, id, legacyHistory)
	if err != nil {
		return nil, harness.Snapshot{}, nil, err
	}

	snapshot, err = e.readSnapshot(ctx, session)
	if err != nil {
		return session, harness.Snapshot{}, nil, fmt.Errorf("read Agentic recovery snapshot: %w", err)
	}
	if snapshot.State == harness.SessionSuspended && snapshot.Suspension != nil {
		if snapshot.Suspension.Kind != indeterminateSuspensionKind {
			return session, snapshot, nil, fmt.Errorf("session is suspended for unsupported recovery state %q", snapshot.Suspension.Kind)
		}
		resolutions, names, parseErr := unknownOutcomeResolutions(snapshot.Suspension.Payload)
		if parseErr != nil {
			return session, snapshot, nil, parseErr
		}
		_, resumeErr := session.Resume(ctx, harness.ResumeRequest{
			SuspensionID: snapshot.Suspension.ID,
			Resolutions:  resolutions,
		})
		if resumeErr != nil {
			return session, snapshot, names, fmt.Errorf("resume indeterminate tool frontier: %w", resumeErr)
		}
		uncertainTools = names
		snapshot, err = e.readSnapshot(ctx, session)
		if err != nil {
			return session, harness.Snapshot{}, uncertainTools, fmt.Errorf("read recovered Agentic snapshot: %w", err)
		}
	}
	if snapshot.State == harness.SessionRunning {
		if err = session.WaitForIdle(ctx); err != nil {
			return session, snapshot, uncertainTools, fmt.Errorf("wait for recovered Agentic run: %w", err)
		}
		snapshot, err = e.readSnapshot(ctx, session)
		if err != nil {
			return session, harness.Snapshot{}, uncertainTools, fmt.Errorf("read settled Agentic snapshot: %w", err)
		}
	}
	if snapshot.State == harness.SessionSuspended {
		return session, snapshot, uncertainTools, fmt.Errorf("session remains suspended")
	}
	return session, snapshot, uncertainTools, nil
}

func (e *Engine) readSnapshot(ctx context.Context, session *harness.Session[string]) (snapshot harness.Snapshot, err error) {
	started := time.Now()
	ctx, span := e.telemetry.StartSpan(ctx, "coder.session.snapshot")
	defer func() {
		outcome := recoveryOutcome(err)
		span.SetAttributes(attribute.String("coder.outcome", outcome))
		if err != nil {
			span.SetStatus(codes.Error, "session snapshot failed")
		}
		e.telemetry.RecordSnapshot(ctx, outcome, time.Since(started))
		span.End()
	}()
	snapshot, err = session.Snapshot(ctx)
	return snapshot, err
}

func recoveryOutcome(err error) string {
	if err == nil {
		return "completed"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	return "failed"
}

func unknownOutcomeResolutions(data json.RawMessage) ([]harness.ToolResolution, []string, error) {
	var payload indeterminatePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, nil, fmt.Errorf("decode indeterminate tool frontier: %w", err)
	}
	if payload.Version != 1 || len(payload.Calls) == 0 {
		return nil, nil, fmt.Errorf("invalid indeterminate tool frontier payload")
	}

	resolutions := make([]harness.ToolResolution, 0, len(payload.Calls))
	names := make([]string, 0, len(payload.Calls))
	seen := make(map[string]struct{}, len(payload.Calls))
	for _, call := range payload.Calls {
		if call.State != harnessrepair.PendingIndeterminate {
			return nil, nil, fmt.Errorf("tool call %q is not marked indeterminate", call.ID)
		}
		if call.ID == "" {
			return nil, nil, fmt.Errorf("indeterminate tool frontier contains an empty call ID")
		}
		if _, exists := seen[call.ID]; exists {
			return nil, nil, fmt.Errorf("indeterminate tool frontier contains duplicate call ID %q", call.ID)
		}
		seen[call.ID] = struct{}{}
		name := call.Name
		if name == "" {
			name = "unknown tool"
		}
		names = append(names, name)
		resolutions = append(resolutions, harness.ToolResolution{
			CallID: call.ID,
			Action: harness.ResolutionExternalResult,
			Reason: "execution was interrupted after the handler started; the outcome cannot be confirmed",
			Result: map[string]any{
				"status":  "unknown",
				"message": "The application stopped after this tool started but before its result was durably recorded. Its side effects may or may not have happened. This tool was not executed again. Inspect the relevant workspace or external system before assuming the operation succeeded or failed.",
			},
		})
	}
	return resolutions, names, nil
}

// runStream adapts the Harness observation stream to the existing Coder TUI
// stream contract. Durable cursor events are drained through the settled
// snapshot before the stream closes, while previews remain transient.
func (e *Engine) runStream(ctx context.Context, session *harness.Session[string], prompt string, afterCursor uint64) *agentic.StreamResult {
	started := time.Now()
	ctx = toolbudget.WithContext(ctx, toolbudget.New(e.maxToolCalls))
	runCtx, runSpan := e.telemetry.StartSpan(ctx, "coder.agent.run",
		attribute.String("gen_ai.request.model", e.modelConfig.Model),
		attribute.String("coder.model.provider", e.modelConfig.Provider),
	)
	observations := session.Observe(harness.ObserveOptions{
		AfterCursor: afterCursor,
		Buffer:      observationBufferSize,
		Preview:     true,
	})
	events := make(chan agentic.StreamEvent, observationBufferSize)
	stream := agentic.NewStreamResult(events)

	go func() {
		outcome := "interrupted"
		defer close(events)
		defer observations.Close()
		defer func() {
			runSpan.SetAttributes(attribute.String("coder.outcome", outcome))
			if outcome == "failed" || outcome == "deadline_exceeded" {
				runSpan.SetStatus(codes.Error, outcome)
			}
			e.telemetry.RecordAgentRun(runCtx, outcome, time.Since(started))
			runSpan.End()
		}()

		type promptResult struct {
			execution *agentic.Execution[string]
			err       error
			snapshot  harness.Snapshot
			snapErr   error
		}
		completed := make(chan promptResult, 1)
		go func() {
			execution, promptErr := session.Prompt(runCtx, agentic.NewTextMessage(agentic.RoleUser, prompt))
			snapshot, snapshotErr := e.readSnapshot(context.WithoutCancel(runCtx), session)
			completed <- promptResult{execution: execution, err: promptErr, snapshot: snapshot, snapErr: snapshotErr}
		}()

		observationEvents := observations.Events()
		observationErrors := observations.Errors()
		var result *promptResult
		var highestCursor uint64
		previewedTextByTurn := make(map[int]string)
		seenToolCalls := make(map[string]bool)
		var observationErr error
		ctxDone := ctx.Done()

		for result == nil || (observationEvents != nil && highestCursor < result.snapshot.Cursor) {
			select {
			case value, ok := <-observationEvents:
				if !ok {
					observationEvents = nil
					continue
				}
				if value.Cursor > highestCursor {
					highestCursor = value.Cursor
				}
				forwardObservation(events, value, previewedTextByTurn, seenToolCalls)
			case err, ok := <-observationErrors:
				if !ok {
					observationErrors = nil
					continue
				}
				if err != nil {
					observationErr = err
					observationEvents = nil
					observationErrors = nil
				}
			case value := <-completed:
				result = &value
			case <-ctxDone:
				ctxDone = nil
			}
		}

		if result == nil {
			return
		}
		if result.snapErr != nil {
			if result.err == nil {
				result.err = fmt.Errorf("read final Agentic snapshot: %w", result.snapErr)
			}
		}
		status := agentic.ExecutionCompleted
		if result.execution != nil {
			status = result.execution.Status
		} else if result.err != nil {
			status = agentic.ExecutionFailed
		}
		stream.SetSnapshot(agentic.ExecutionSnapshot{
			Status:     status,
			Messages:   result.snapshot.Messages,
			Usage:      result.snapshot.Usage,
			Suspension: result.snapshot.Suspension,
		})

		if result.err == nil {
			result.err = executionStatusError(status)
		}
		if result.err == nil && observationErr != nil {
			result.err = fmt.Errorf("observe Agentic execution: %w", observationErr)
		}
		if result.err != nil {
			outcome = agentRunOutcome(status, result.err)
			events <- agentic.StreamEvent{Type: agentic.StreamEventError, Error: result.err}
			return
		}
		outcome = "completed"
		usage := result.snapshot.Usage
		events <- agentic.StreamEvent{Type: agentic.StreamEventDone, Usage: &usage}
	}()

	return stream
}

func agentRunOutcome(status agentic.ExecutionStatus, err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return recoveryOutcome(err)
	}
	switch status {
	case agentic.ExecutionCompleted:
		if err != nil {
			return "failed"
		}
		return "completed"
	case agentic.ExecutionSuspended:
		return "suspended"
	case agentic.ExecutionStopped:
		return "stopped"
	case agentic.ExecutionInterrupted:
		return "interrupted"
	case agentic.ExecutionFailed:
		return "failed"
	default:
		return recoveryOutcome(err)
	}
}

func executionStatusError(status agentic.ExecutionStatus) error {
	switch status {
	case agentic.ExecutionCompleted:
		return nil
	case agentic.ExecutionSuspended:
		return fmt.Errorf("agent execution suspended pending a resolution")
	case agentic.ExecutionStopped:
		return fmt.Errorf("agent execution stopped before completion")
	case agentic.ExecutionInterrupted:
		return fmt.Errorf("agent execution interrupted")
	case agentic.ExecutionFailed:
		return fmt.Errorf("agent execution failed")
	default:
		return fmt.Errorf("agent execution returned unknown status %d", status)
	}
}

func forwardObservation(
	out chan<- agentic.StreamEvent,
	value harness.Observation,
	previewedTextByTurn map[int]string,
	seenToolCalls map[string]bool,
) {
	sendTool := func(tool harness.Observation) {
		if tool.Tool == nil || seenToolCalls[tool.Tool.CallID] || tool.Tool.CallID == "" {
			return
		}
		seenToolCalls[tool.Tool.CallID] = true
		call := agentic.ToolUse{ID: tool.Tool.CallID, Name: tool.Tool.Name}
		out <- agentic.StreamEvent{Type: agentic.StreamEventToolCallStart, ToolUse: &call}
	}

	switch value.Kind {
	case "text.delta":
		if value.TextDelta != "" {
			previewedTextByTurn[value.Turn] += value.TextDelta
			out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: value.TextDelta}
		}
	case "thinking.delta":
		if value.Thinking != nil && value.Thinking.Text != "" {
			out <- agentic.StreamEvent{
				Type:         agentic.StreamEventThinkingDelta,
				Delta:        value.Thinking.Text,
				ProviderName: value.Thinking.ProviderName,
				ThinkingID:   value.Thinking.ThinkingID,
			}
		}
	case "tool.planned", "tool.started":
		if value.Tool != nil {
			sendTool(value)
		}
		for _, tool := range value.Tools {
			copy := harness.Observation{Tool: &tool}
			sendTool(copy)
		}
	case "assistant.committed":
		if value.Message != nil {
			committedText := value.Message.Text
			previewedText := previewedTextByTurn[value.Turn]
			if committedText != "" && !strings.HasPrefix(committedText, previewedText) {
				out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: committedText}
			} else if len(committedText) > len(previewedText) {
				out <- agentic.StreamEvent{Type: agentic.StreamEventTextDelta, Delta: committedText[len(previewedText):]}
			}
			previewedTextByTurn[value.Turn] = ""
			for _, tool := range value.Message.Tools {
				copy := harness.Observation{Tool: &tool}
				sendTool(copy)
			}
		}
	case "tool.result":
		if value.Tool != nil {
			out <- agentic.StreamEvent{Type: agentic.StreamEventToolResult, ToolCallID: value.Tool.CallID}
		}
	}
}
