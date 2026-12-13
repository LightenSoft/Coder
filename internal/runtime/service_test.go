package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentic "github.com/regularkevvv/agentic"

	"github.com/ubpat16/coder/internal/approval"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/cost"
	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/model"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/usage"
)

func newEngineServiceFixture(
	t *testing.T,
	hasExistingSession bool,
	agent *fakeAgentRuntime,
) (*engineService, *Runtime, *session.Store) {
	return newEngineServiceFixtureWithSetup(t, hasExistingSession, agent, nil)
}

func newEngineServiceFixtureWithSetup(
	t *testing.T,
	hasExistingSession bool,
	agent *fakeAgentRuntime,
	setup func(*session.Store, string),
) (*engineService, *Runtime, *session.Store) {
	t.Helper()
	store, err := session.NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test/provider-model")
	if err != nil {
		t.Fatal(err)
	}
	if agent == nil {
		agent = &fakeAgentRuntime{}
	}
	if setup != nil {
		setup(store, sessionID)
	}
	holder := &agentRuntimeHolder{}
	holder.Set(agent)

	executor := engine.OperationExecutorFunc(func(ctx context.Context, _ engine.Operation, _ string, _ func(engine.Event)) (engine.OperationResult, error) {
		<-ctx.Done()
		return engine.OperationResult{}, ctx.Err()
	})
	operations, err := engine.NewOperationManager(context.Background(), store, executor, engine.OperationManagerOptions{
		Reconciler: agentOperationReconciler{agent: holder, sessions: store},
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{
		Config:           config.Default(),
		Version:          "test-version",
		Sessions:         store,
		SessionID:        sessionID,
		HasActiveSession: hasExistingSession,
		Operations:       operations,
		agentProvider:    holder,
	}
	service := newEngineService(runtime)
	runtime.Service = service
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = operations.Close(ctx)
	})
	return service, runtime, store
}

func TestEngineServiceCreatesListsAndClosesSessions(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, false, nil)
	originalSessionID := runtime.SessionID

	listed, err := service.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if len(listed) != 1 || listed[0].ID != runtime.SessionID || listed[0].State != engine.SessionStateActive {
		t.Fatalf("initial sessions = %#v", listed)
	}

	created, err := service.CreateSession(context.Background(), engine.CreateSessionRequest{Model: "  local/model-v2  "})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	if created.ID == originalSessionID || created.Model != "local/model-v2" || created.State != engine.SessionStateActive {
		t.Fatalf("created session = %#v", created)
	}
	if runtime.SessionID != created.ID {
		t.Fatalf("runtime active session = %q, want %q", runtime.SessionID, created.ID)
	}

	listed, err = service.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions() after create error = %v", err)
	}
	states := make(map[string]engine.SessionState, len(listed))
	for _, value := range listed {
		states[value.ID] = value.State
	}
	if states[created.ID] != engine.SessionStateActive || states[originalSessionID] != engine.SessionStateInactive {
		t.Fatalf("session activation states after create = %#v", states)
	}

	if err := service.CloseSession(context.Background(), engine.CloseSessionRequest{SessionID: created.ID}); err != nil {
		t.Fatalf("CloseSession() error = %v", err)
	}
	listed, err = service.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions() after close error = %v", err)
	}
	var closed engine.Session
	for _, value := range listed {
		if value.ID == created.ID {
			closed = value
		}
	}
	if closed.ID == "" || closed.State != engine.SessionStateInactive {
		t.Fatalf("closed session summary = %#v", closed)
	}
	conversationID, err := store.LoadConversationID(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.agentProvider.current().(*fakeAgentRuntime).closedConversationID != conversationID {
		t.Fatal("closing the logical session did not release its active conversation generation")
	}
}

func TestEngineServicePreviewsOnlyBoundedRedactedTerminalOutput(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)
	got, err := service.PreviewTerminalOutput(context.Background(), engine.PreviewTerminalOutputRequest{
		Text: "{\"password\":\"sensitive value\",\"status\":\"failed\"}",
	})
	if err != nil {
		t.Fatalf("PreviewTerminalOutput() error = %v", err)
	}
	if strings.Contains(got.Preview, "sensitive value") || !strings.Contains(got.Preview, "[REDACTED]") {
		t.Fatalf("preview leaked sensitive text: %#v", got)
	}
	if _, err := service.PreviewTerminalOutput(context.Background(), engine.PreviewTerminalOutputRequest{}); err == nil {
		t.Fatal("PreviewTerminalOutput() accepted empty output")
	}
	if _, err := service.PreviewTerminalOutput(context.Background(), engine.PreviewTerminalOutputRequest{Text: strings.Repeat("x", maxSharedTerminalSelectionBytes+1)}); err == nil {
		t.Fatal("PreviewTerminalOutput() accepted oversized output")
	}
}

func TestEngineServiceListsWorkspaceAgentTasks(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	service.setRecovery(runtime.SessionID, engine.SessionRecovery{State: engine.RecoveryStateClean})
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID: runtime.SessionID, IdempotencyKey: "task-list-service", Prompt: "inspect tests",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}

	listed, err := service.ListOperations(context.Background(), engine.ListOperationsRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("ListOperations() error = %v", err)
	}
	if len(listed.Operations) != 1 || listed.Operations[0].ID != operation.ID || listed.Truncated {
		t.Fatalf("ListOperations() = %#v, want the accepted operation", listed)
	}
	if _, err := service.ListOperations(context.Background(), engine.ListOperationsRequest{SessionID: "ffffffffffffffffffffffff"}); err == nil {
		t.Fatal("ListOperations() accepted a session outside this workspace")
	}
}

func TestSubmitOperationPersistsSessionTitleBeforeReturning(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, true, nil)
	service.setRecovery(runtime.SessionID, engine.SessionRecovery{State: engine.RecoveryStateClean})
	request := engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "persist-session-title",
		Prompt:         "  Implement reliable   session titles  ",
	}

	operation, err := service.SubmitOperation(context.Background(), request)
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}

	listed, err := service.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if len(listed) != 1 || listed[0].Title != "Implement reliable session titles" {
		t.Fatalf("session summaries = %#v, want title derived from accepted prompt", listed)
	}

	transcript, err := store.LoadTranscript(runtime.SessionID)
	if err != nil {
		t.Fatalf("LoadTranscript() error = %v", err)
	}
	if len(transcript.Records) != 0 {
		t.Fatalf("session title metadata unexpectedly changed the visible chat transcript: %#v", transcript.Records)
	}

	// Retrying the accepted operation returns the same operation and preserves
	// the title without creating another metadata record.
	retried, err := service.SubmitOperation(context.Background(), request)
	if err != nil {
		t.Fatalf("idempotent SubmitOperation() retry error = %v", err)
	}
	if retried.ID != operation.ID {
		t.Fatalf("retry operation ID = %q, want %q", retried.ID, operation.ID)
	}
	listed, err = service.ListSessions(context.Background())
	if err != nil {
		t.Fatalf("ListSessions() after retry error = %v", err)
	}
	if len(listed) != 1 || listed[0].Title != "Implement reliable session titles" {
		t.Fatalf("session summaries after retry = %#v", listed)
	}
}

func TestSessionRecoverySnapshotIsMetadataOnlyAndRedactsTitle(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, true, nil)
	if err := store.Append(runtime.SessionID, session.Record{Type: "user", Content: "Inspect API_KEY=super-secret-value safely"}); err != nil {
		t.Fatal(err)
	}

	snapshot, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("GetSessionRecoverySnapshot() error = %v", err)
	}
	if snapshot.Recovery.State != engine.RecoveryStateUnknown {
		t.Fatalf("recovery state = %q, want unknown before resume", snapshot.Recovery.State)
	}
	if strings.Contains(snapshot.Session.Title, "super-secret-value") {
		t.Fatalf("session title leaked a credential: %q", snapshot.Session.Title)
	}

	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "super-secret-value") || strings.Contains(string(encoded), `"transcript"`) {
		t.Fatalf("recovery snapshot unexpectedly contains transcript or credential data: %s", encoded)
	}
	if snapshot.Session.LastOperation != nil {
		t.Fatalf("session without operations has a last-operation snapshot: %#v", snapshot.Session.LastOperation)
	}
}

func TestResumeSessionRestoresTranscriptAndConversationGeneration(t *testing.T) {
	agent := &fakeAgentRuntime{}
	service, runtime, store := newEngineServiceFixture(t, true, agent)

	if err := store.Append(runtime.SessionID, session.Record{Type: "user", Content: "Old conversation should be hidden"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(runtime.SessionID, session.Record{Type: "assistant", Content: "Old response"}); err != nil {
		t.Fatal(err)
	}
	conversationID, err := store.ResetConversation(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(runtime.SessionID, session.Record{Type: "user", Content: "Restore the current session"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(runtime.SessionID, session.Record{Type: "assistant", Content: "Session restored"}); err != nil {
		t.Fatal(err)
	}

	result, err := service.ResumeSession(context.Background(), engine.ResumeSessionRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("ResumeSession() error = %v", err)
	}
	if result.Recovery.State != engine.RecoveryStateClean {
		t.Fatalf("recovery = %#v, want clean", result.Recovery)
	}
	if len(result.Transcript) != 2 ||
		result.Transcript[0].Role != engine.TranscriptRoleUser ||
		result.Transcript[0].Content != "Restore the current session" ||
		result.Transcript[1].Role != engine.TranscriptRoleAssistant {
		t.Fatalf("restored transcript = %#v", result.Transcript)
	}
	if agent.recoverCalls != 1 || agent.recoverConversationID != conversationID {
		t.Fatalf("recovery calls=%d conversation=%q, want one call for generation %q", agent.recoverCalls, agent.recoverConversationID, conversationID)
	}
	if result.Session.State != engine.SessionStateActive {
		t.Fatalf("resumed session state = %q, want active", result.Session.State)
	}
}

func TestResumeSessionImportsLegacyCLIHistory(t *testing.T) {
	agent := &fakeAgentRuntime{}
	service, runtime, store := newEngineServiceFixture(t, true, agent)
	messages := []agentic.Message{
		agentic.NewTextMessage(agentic.RoleUser, "legacy CLI request"),
		agentic.NewTextMessage(agentic.RoleAssistant, "legacy CLI response"),
	}
	historyData, err := agentic.NewHistory(messages...).SaveJSON()
	if err != nil {
		t.Fatalf("SaveJSON() error = %v", err)
	}
	if err := store.SaveHistory(runtime.SessionID, historyData); err != nil {
		t.Fatalf("SaveHistory() error = %v", err)
	}

	result, err := service.ResumeSession(context.Background(), engine.ResumeSessionRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("ResumeSession() error = %v", err)
	}
	if len(agent.recoverHistory) != 2 ||
		agent.recoverHistory[0].GetTextContent() != "legacy CLI request" ||
		agent.recoverHistory[1].GetTextContent() != "legacy CLI response" {
		t.Fatalf("legacy history forwarded to recovery = %#v", agent.recoverHistory)
	}
	if len(result.Transcript) != 0 {
		t.Fatalf("legacy provider history should not be exposed as visible transcript: %#v", result.Transcript)
	}
}

func TestCloseSessionRejectsUnresolvedOperation(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "close-session-test",
		Prompt:         "wait until cancelled",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}

	err = service.CloseSession(context.Background(), engine.CloseSessionRequest{SessionID: runtime.SessionID})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("CloseSession() error = %v, want conflict", err)
	}
	if _, err := service.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		active, activeErr := runtime.Operations.HasActiveOperation(context.Background(), runtime.SessionID)
		if activeErr != nil {
			t.Fatal(activeErr)
		}
		if !active {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("cancelled operation did not release its session")
		}
		time.Sleep(time.Millisecond)
	}
	if err := service.CloseSession(context.Background(), engine.CloseSessionRequest{SessionID: runtime.SessionID}); err != nil {
		t.Fatalf("CloseSession() after cancellation error = %v", err)
	}
}

func TestResumeSessionReconcilesInterruptedOperationAfterRestart(t *testing.T) {
	agent := &fakeAgentRuntime{uncertain: []string{"run_command"}}
	service, runtime, _ := newEngineServiceFixtureWithSetup(t, true, agent, func(store *session.Store, sessionID string) {
		seedInterruptedOperation(t, store, sessionID)
	})

	result, err := service.ResumeSession(context.Background(), engine.ResumeSessionRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("ResumeSession() error = %v", err)
	}
	if result.Recovery.State != engine.RecoveryStateRecovered ||
		len(result.Recovery.UncertainToolNames) != 1 ||
		result.Recovery.UncertainToolNames[0] != "run_command" {
		t.Fatalf("recovery = %#v, want recovered with unknown run_command outcome", result.Recovery)
	}
	if result.Session.LastOperation == nil || result.Session.LastOperation.State != engine.OperationStateInterrupted {
		t.Fatalf("last operation = %#v, want interrupted after reconciliation", result.Session.LastOperation)
	}
	if agent.recoverCalls != 1 {
		t.Fatalf("RecoverSession called %d times, want once through operation reconciliation", agent.recoverCalls)
	}
}

func TestResumeSessionKeepsUnknownOutcomeBlockedWhenReconciliationFails(t *testing.T) {
	agent := &fakeAgentRuntime{recoverErr: errors.New("private checkpoint details")}
	service, runtime, _ := newEngineServiceFixtureWithSetup(t, true, agent, func(store *session.Store, sessionID string) {
		seedInterruptedOperation(t, store, sessionID)
	})

	result, err := service.ResumeSession(context.Background(), engine.ResumeSessionRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("ResumeSession() error = %v", err)
	}
	if result.Recovery.State != engine.RecoveryStateNeedsAttention {
		t.Fatalf("recovery = %#v, want needs_attention", result.Recovery)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "private checkpoint details") {
		t.Fatalf("resume response leaked local recovery error: %s", encoded)
	}
	_, err = service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "must-not-replay",
		Prompt:         "do not blindly rerun uncertain work",
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("SubmitOperation() error = %v, want failed_precondition", err)
	}
	if result.Session.LastOperation == nil || result.Session.LastOperation.State != engine.OperationStateNeedsReconciliation {
		t.Fatalf("last operation = %#v, want needs_reconciliation", result.Session.LastOperation)
	}
}

func TestSubmitOperationRetryReturnsNeedsReconciliationRecord(t *testing.T) {
	service, runtime, _ := newEngineServiceFixtureWithSetup(t, true, nil, func(store *session.Store, sessionID string) {
		seedInterruptedOperation(t, store, sessionID)
	})
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "crashed-submit",
		Prompt:         "maybe applied",
	})
	if err != nil {
		t.Fatalf("idempotent SubmitOperation() retry error = %v", err)
	}
	if operation.ID != "op_"+strings.Repeat("c", 32) || operation.State != engine.OperationStateNeedsReconciliation {
		t.Fatalf("idempotent retry returned %#v, want original needs_reconciliation record", operation)
	}
	if _, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "crashed-submit",
		Prompt:         "different prompt",
	}); !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("idempotency key reuse error = %v, want conflict", err)
	}
}

func TestSubmitOperationAcceptsDurablyReconciledSessionAfterRestart(t *testing.T) {
	service, runtime, _ := newEngineServiceFixtureWithSetup(t, true, nil, func(store *session.Store, sessionID string) {
		seedReconciledOperation(t, store, sessionID)
	})
	snapshot, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{SessionID: runtime.SessionID})
	if err != nil {
		t.Fatalf("GetSessionRecoverySnapshot() error = %v", err)
	}
	if snapshot.Recovery.State != engine.RecoveryStateClean {
		t.Fatalf("persisted recovery state = %q, want clean", snapshot.Recovery.State)
	}
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "after-reconciled-restart",
		Prompt:         "continue from the durable checkpoint",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() after durable reconciliation error = %v", err)
	}
	if operation.ID == "" {
		t.Fatal("SubmitOperation() returned an empty operation ID")
	}
	if _, err := service.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() error = %v", err)
	}
}

func seedReconciledOperation(t *testing.T, store *session.Store, sessionID string) {
	t.Helper()
	now := time.Now().UTC()
	record := struct {
		Version            int              `json:"version"`
		IdempotencyKeyHash string           `json:"idempotency_key_hash"`
		EventSequence      uint64           `json:"event_sequence"`
		RequestFingerprint string           `json:"request_fingerprint"`
		Operation          engine.Operation `json:"operation"`
	}{
		Version:            1,
		IdempotencyKeyHash: strings.Repeat("d", 64),
		EventSequence:      256,
		RequestFingerprint: strings.Repeat("e", 64),
		Operation: engine.Operation{
			ID:          "op_" + strings.Repeat("f", 32),
			SessionID:   sessionID,
			Kind:        engine.OperationKindPrompt,
			State:       engine.OperationStateInterrupted,
			SubmittedAt: now.Add(-time.Minute),
			StartedAt:   now.Add(-time.Minute),
			UpdatedAt:   now,
			Reconciliation: &engine.OperationReconciliation{
				State:        engine.RecoveryStateClean,
				ReconciledAt: now,
			},
		},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendOperationRecord(sessionID, data); err != nil {
		t.Fatalf("AppendOperationRecord() error = %v", err)
	}
}

func TestSessionRecoverySnapshotRejectsInvalidAndMissingIDs(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)
	if _, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{SessionID: "../../escape"}); !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("invalid session ID error = %v, want invalid_argument", err)
	}
	if _, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{SessionID: "0123456789abcdef01234567"}); !engine.IsCode(err, engine.CodeNotFound) {
		t.Fatalf("missing session error = %v, want not_found", err)
	}
}

func TestEngineServiceCloseIsIdempotentAndUpdatesHealth(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)
	if err := service.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := service.Close(context.Background()); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	health, err := service.Health(context.Background())
	if err != nil {
		t.Fatalf("Health() after close error = %v", err)
	}
	if health.State != engine.ServiceStateStopped {
		t.Fatalf("service state = %q, want stopped", health.State)
	}
	if err := service.Start(context.Background()); !engine.IsCode(err, engine.CodeUnavailable) {
		t.Fatalf("Start() after close error = %v, want unavailable", err)
	}
}

func seedInterruptedOperation(t *testing.T, store *session.Store, sessionID string) {
	t.Helper()
	now := time.Now().UTC()
	request := engine.SubmitOperationRequest{SessionID: sessionID, IdempotencyKey: "crashed-submit", Prompt: "maybe applied"}
	idempotencyHash := sha256.Sum256([]byte(request.IdempotencyKey))
	fingerprint := sha256.Sum256([]byte(request.SessionID + "\x00" + request.Prompt))
	record := struct {
		Version            int              `json:"version"`
		IdempotencyKeyHash string           `json:"idempotency_key_hash"`
		EventSequence      uint64           `json:"event_sequence"`
		RequestFingerprint string           `json:"request_fingerprint"`
		Operation          engine.Operation `json:"operation"`
	}{
		Version:            1,
		IdempotencyKeyHash: hex.EncodeToString(idempotencyHash[:]),
		EventSequence:      256,
		RequestFingerprint: hex.EncodeToString(fingerprint[:]),
		Operation: engine.Operation{
			ID:          "op_" + strings.Repeat("c", 32),
			SessionID:   sessionID,
			Kind:        engine.OperationKindPrompt,
			State:       engine.OperationStateRunning,
			SubmittedAt: now,
			StartedAt:   now,
			UpdatedAt:   now,
		},
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendOperationRecord(sessionID, data); err != nil {
		t.Fatalf("AppendOperationRecord() error = %v", err)
	}
}

func TestSelectModelRejectsInvalidProviderAndEndpoint(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)

	_, err := service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "unknown-provider",
		Model:    "model",
	})
	if !engine.IsCode(err, engine.CodeInvalidArgument) {
		t.Fatalf("unsupported provider error = %v, want invalid_argument", err)
	}

	for _, endpoint := range []string{
		"",
		"file:///tmp/model",
		"http://user:password@example.test/v1",
		"https://example.test/v1?token=secret",
		"https://example.test/v1#fragment",
	} {
		_, err := service.SelectModel(context.Background(), engine.SelectModelRequest{
			Provider: "openai_compatible",
			BaseURL:  endpoint,
			Model:    "model",
		})
		if !engine.IsCode(err, engine.CodeInvalidArgument) {
			t.Errorf("endpoint %q error = %v, want invalid_argument", endpoint, err)
		}
	}
}

func TestSelectModelRejectsWhileOperationIsUnresolved(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "model-switch-conflict",
		Prompt:         "hold the operation",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}

	_, err = service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "openai_compatible",
		BaseURL:  "http://127.0.0.1:8000/v1",
		Model:    "new-model",
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("SelectModel() with active operation error = %v, want conflict", err)
	}
	if got := runtime.Operations.ActiveOperationCount(); got != 1 {
		t.Fatalf("active operation count = %d, want 1", got)
	}
	_, _ = service.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: operation.ID})
}

func TestSelectModelRejectsWhileApprovalIsPending(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	runtime.Approval = approval.NewBroker()
	requests := runtime.Approval.Requests()
	result := make(chan error, 1)
	ctx := approval.WithOperationScope(context.Background(), "operation-awaiting-approval", runtime.SessionID)
	go func() {
		_, err := runtime.Approval.Ask(ctx, agentic.ToolUse{Name: "run_command"})
		result <- err
	}()

	var request approval.Request
	select {
	case request = <-requests:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pending approval")
	}
	_, err := service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "openai_compatible",
		BaseURL:  "http://127.0.0.1:8000/v1",
		Model:    "new-model",
	})
	if !engine.IsCode(err, engine.CodeConflict) {
		t.Fatalf("SelectModel() with pending approval error = %v, want conflict", err)
	}
	if err := runtime.Approval.Resolve(request, true); err != nil {
		t.Fatalf("resolve approval: %v", err)
	}
	select {
	case askErr := <-result:
		if askErr != nil {
			t.Fatalf("Ask() error = %v", askErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for approval request to settle")
	}
}

func TestSelectModelRequiresSessionRecoveryBeforeSwitching(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, true, nil)
	service.setRecovery(runtime.SessionID, engine.SessionRecovery{
		State: engine.RecoveryStateNeedsAttention,
	})
	_, err := service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "openai_compatible",
		BaseURL:  "http://127.0.0.1:8000/v1",
		Model:    "new-model",
	})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("SelectModel() during recovery error = %v, want failed_precondition", err)
	}
}

func TestSelectModelPersistsConfigAndSessionMetadataWithoutExposingCredential(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	const secret = "model-selection-test-secret"
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("CODER_MODEL_SELECTION_KEY", secret)

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "initial-model"
	cfg.Model.APIKeyEnv = "CODER_MODEL_SELECTION_KEY"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")
	configPath := filepath.Join(root, "config.toml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	runtime, err := New(context.Background(), Options{
		Config:        cfg,
		ConfigPath:    configPath,
		WorkspaceRoot: workspaceRoot,
		Version:       "test",
	})
	if err != nil {
		t.Fatalf("New() runtime error = %v", err)
	}
	defer runtime.Close(nil)

	snapshot, err := runtime.Service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "openai_compatible",
		BaseURL:  cfg.Model.BaseURL,
		Model:    "selected-model",
	})
	if err != nil {
		t.Fatalf("SelectModel() error = %v", err)
	}
	if snapshot.Provider != "openai_compatible" || snapshot.Model != "selected-model" || !snapshot.CredentialPresent {
		t.Fatalf("model snapshot = %#v", snapshot)
	}
	if runtime.Config.Model.Model != "selected-model" || runtime.Engine == nil {
		t.Fatalf("runtime model was not switched: config=%#v engine=%p", runtime.Config.Model, runtime.Engine)
	}

	persisted, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load persisted config: %v", err)
	}
	if persisted.Model.Model != "selected-model" || persisted.Model.Provider != "openai_compatible" {
		t.Fatalf("persisted model config = %#v", persisted.Model)
	}
	if persisted.Model.APIKey != "" || persisted.Model.APIKeyEnv != "CODER_MODEL_SELECTION_KEY" {
		t.Fatalf("persisted config should contain only the credential reference: %#v", persisted.Model)
	}
	summaries, err := runtime.Sessions.List()
	if err != nil {
		t.Fatalf("list session summaries: %v", err)
	}
	if len(summaries) != 1 || summaries[0].Model != "openai_compatible/selected-model" {
		t.Fatalf("session model metadata = %#v", summaries)
	}

	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), secret) {
		t.Fatalf("model snapshot leaked environment credential: %s", encoded)
	}
}

func TestSelectModelReturnsTypedUnavailableProviderError(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	previous := runtime.Config.Model
	_, err := service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "lm_studio",
		BaseURL:  "http://127.0.0.1:1/v1",
		Model:    "missing-model",
	})
	if !engine.IsCode(err, engine.CodeUnavailable) {
		t.Fatalf("unavailable provider error = %v, want unavailable", err)
	}
	if runtime.Config.Model != previous {
		t.Fatalf("runtime model changed after failed preflight: got %#v, want %#v", runtime.Config.Model, previous)
	}
}

func TestMapModelPreflightErrorUsesStableServiceCodes(t *testing.T) {
	for _, test := range []struct {
		kind string
		want engine.ErrorCode
	}{
		{kind: "invalid_model", want: engine.CodeInvalidArgument},
		{kind: "credentials_required", want: engine.CodeFailedPrecondition},
		{kind: "credentials_invalid", want: engine.CodeFailedPrecondition},
		{kind: "model_not_found", want: engine.CodeNotFound},
		{kind: "unavailable", want: engine.CodeUnavailable},
		{kind: "unexpected", want: engine.CodeFailedPrecondition},
	} {
		t.Run(test.kind, func(t *testing.T) {
			err := mapModelPreflightError(&model.PreflightError{
				Kind:    test.kind,
				Message: "safe summary",
			})
			if !engine.IsCode(err, test.want) {
				t.Fatalf("mapped error = %v, want code %q", err, test.want)
			}
		})
	}
}

func TestSelectModelDoesNotCarryCredentialsToAnotherProviderEndpoint(t *testing.T) {
	root := t.TempDir()
	workspaceRoot := filepath.Join(root, "workspace")
	if err := os.MkdirAll(workspaceRoot, 0o700); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	const previousSecret = "old-provider-secret"
	const nextSecret = "new-openai-secret"
	t.Setenv("CODER_OLD_PROVIDER_KEY", previousSecret)
	t.Setenv("OPENAI_API_KEY", nextSecret)

	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if got := r.Header.Get("Authorization"); got != "Bearer "+nextSecret {
			t.Errorf("new provider authorization = %q, want only the new provider credential", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-next"}]}`))
	}))
	defer server.Close()

	cfg := config.Default()
	cfg.Model.Provider = "openai_compatible"
	cfg.Model.BaseURL = "http://127.0.0.1:1/v1"
	cfg.Model.Model = "old-model"
	cfg.Model.APIKeyEnv = "CODER_OLD_PROVIDER_KEY"
	cfg.Sessions.Directory = filepath.Join(root, "sessions")
	configPath := filepath.Join(root, "config.toml")
	if err := config.Save(configPath, cfg); err != nil {
		t.Fatalf("save initial config: %v", err)
	}

	runtime, err := New(context.Background(), Options{
		Config:        cfg,
		ConfigPath:    configPath,
		WorkspaceRoot: workspaceRoot,
		Version:       "test",
	})
	if err != nil {
		t.Fatalf("New() runtime error = %v", err)
	}
	defer runtime.Close(nil)

	snapshot, err := runtime.Service.SelectModel(context.Background(), engine.SelectModelRequest{
		Provider: "openai",
		BaseURL:  server.URL + "/v1",
		Model:    "gpt-next",
	})
	if err != nil {
		t.Fatalf("SelectModel() error = %v", err)
	}
	if snapshot.Provider != "openai" || snapshot.Model != "gpt-next" {
		t.Fatalf("selected model snapshot = %#v", snapshot)
	}
	if requests.Load() < 2 {
		t.Fatalf("new provider received %d discovery/preflight requests, want preflight and snapshot discovery", requests.Load())
	}

	persisted, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load persisted config: %v", err)
	}
	if persisted.Model.APIKey == previousSecret || persisted.Model.APIKeyEnv == "CODER_OLD_PROVIDER_KEY" {
		t.Fatalf("previous provider credential was persisted for the new endpoint: %#v", persisted.Model)
	}
	if runtime.Config.Model.APIKey == previousSecret || runtime.Config.Model.APIKeyEnv == "CODER_OLD_PROVIDER_KEY" {
		t.Fatalf("previous provider credential remained in runtime config: %#v", runtime.Config.Model)
	}
}

type engineUsageRepository struct {
	records  []usage.Record
	filter   usage.Filter
	queryErr error
	events   *[]string
}

func (r *engineUsageRepository) Record(context.Context, usage.Record) error {
	return nil
}

func (r *engineUsageRepository) Query(_ context.Context, filter usage.Filter) ([]usage.Record, error) {
	if r.events != nil {
		*r.events = append(*r.events, "query")
	}
	r.filter = filter
	if r.queryErr != nil {
		return nil, r.queryErr
	}
	records := make([]usage.Record, 0, len(r.records))
	for _, record := range r.records {
		if !filter.From.IsZero() && record.CreatedAt.Before(filter.From) {
			continue
		}
		if !filter.Until.IsZero() && !record.CreatedAt.Before(filter.Until) {
			continue
		}
		if filter.Provider != "" && record.Provider != filter.Provider {
			continue
		}
		if filter.Model != "" && record.Model != filter.Model {
			continue
		}
		if filter.SessionID != "" && record.SessionID != filter.SessionID {
			continue
		}
		if filter.TaskID != "" && record.TaskID != filter.TaskID {
			continue
		}
		records = append(records, record)
	}
	sort.Slice(records, func(i, j int) bool {
		return records[i].CreatedAt.After(records[j].CreatedAt)
	})
	if filter.Limit > 0 && len(records) > filter.Limit {
		records = records[:filter.Limit]
	}
	return records, nil
}

func setUsageCostService(runtime *Runtime, repository usage.Repository, events *[]string) {
	var flush cost.FlushFunc
	if events != nil {
		flush = func(context.Context) error {
			*events = append(*events, "flush")
			return nil
		}
	}
	runtime.CostService = cost.NewService(repository, flush)
}

func TestGetUsageReportFlushesAndAppliesEveryFilter(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	now := time.Now().UTC()
	knownCost := 0.0125
	events := []string{}
	repository := &engineUsageRepository{
		events: &events,
		records: []usage.Record{
			{
				ID: "priced", Provider: "openai_compatible", Model: "gpt-mini", SessionID: runtime.SessionID,
				TaskID: "task-a", EstimatedCostUSD: &knownCost, Currency: usage.CurrencyUSD,
				PricingStatus: usage.PricingPriced, Succeeded: true,
				ModelUsage: usage.ModelUsage{InputTokens: 100, OutputTokens: 50, TotalTokens: 150},
				CreatedAt:  now.Add(-time.Hour),
			},
			{
				ID: "unknown", Provider: "openai_compatible", Model: "gpt-mini", SessionID: runtime.SessionID,
				TaskID: "task-a", PricingStatus: usage.PricingUnknown, Succeeded: false,
				ModelUsage: usage.ModelUsage{InputTokens: 20, TotalTokens: 20},
				CreatedAt:  now.Add(-30 * time.Minute),
			},
			{
				ID: "no-charge", Provider: "openai_compatible", Model: "gpt-mini", SessionID: runtime.SessionID,
				TaskID: "task-a", PricingStatus: usage.PricingNoCharge, Succeeded: true,
				ModelUsage: usage.ModelUsage{InputTokens: 5, TotalTokens: 5},
				CreatedAt:  now.Add(-25 * time.Minute),
			},
			{
				ID: "different-model", Provider: "openai_compatible", Model: "gpt-large", SessionID: runtime.SessionID,
				TaskID: "task-a", EstimatedCostUSD: &knownCost, PricingStatus: usage.PricingPriced,
				CreatedAt: now.Add(-20 * time.Minute),
			},
			{
				ID: "different-provider", Provider: "ollama", Model: "gpt-mini", SessionID: runtime.SessionID,
				TaskID: "task-a", EstimatedCostUSD: &knownCost, PricingStatus: usage.PricingPriced,
				CreatedAt: now.Add(-10 * time.Minute),
			},
			{
				ID: "different-task", Provider: "openai_compatible", Model: "gpt-mini", SessionID: runtime.SessionID,
				TaskID: "task-b", EstimatedCostUSD: &knownCost, PricingStatus: usage.PricingPriced,
				CreatedAt: now.Add(-5 * time.Minute),
			},
		},
	}
	setUsageCostService(runtime, repository, &events)

	filter := engine.UsageReportFilter{
		From: now.Add(-24 * time.Hour), Until: now,
		Provider: "openai_compatible", Model: "gpt-mini", SessionID: runtime.SessionID, TaskID: "task-a",
	}
	report, err := service.GetUsageReport(context.Background(), filter)
	if err != nil {
		t.Fatalf("GetUsageReport() error = %v", err)
	}
	if report.Requests != 3 || report.SucceededRequests != 2 || report.FailedRequests != 1 {
		t.Fatalf("request summary = %#v", report)
	}
	if report.EstimatedSpendUSD != knownCost || report.UnknownPricingRequests != 1 || report.NoChargeRequests != 1 {
		t.Fatalf("pricing summary = spend %.6f unknown %d no-charge %d", report.EstimatedSpendUSD, report.UnknownPricingRequests, report.NoChargeRequests)
	}
	if report.TotalTokens != 175 || report.TrackedTasks != 1 || report.AverageCostTasks != 0 {
		t.Fatalf("token/task summary = %#v", report)
	}
	if len(report.ByProvider) != 1 || report.ByProvider[0].Key != "openai_compatible" || len(report.ByModel) != 1 {
		t.Fatalf("report aggregates = provider %#v model %#v", report.ByProvider, report.ByModel)
	}
	if repository.filter.Provider != "openai_compatible" || repository.filter.Model != "gpt-mini" ||
		repository.filter.SessionID != runtime.SessionID || repository.filter.TaskID != "task-a" ||
		repository.filter.Limit != maxUsageReportRecords+1 {
		t.Fatalf("repository filter = %#v", repository.filter)
	}
	if len(events) != 2 || events[0] != "flush" || events[1] != "query" {
		t.Fatalf("report ordering = %#v, want flush then query", events)
	}
}

func TestGetUsageReportDefaultsToLastThirtyDaysAndHandlesEmptyPeriod(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	repository := &engineUsageRepository{}
	setUsageCostService(runtime, repository, nil)

	before := time.Now().UTC()
	report, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{})
	if err != nil {
		t.Fatalf("GetUsageReport() empty period error = %v", err)
	}
	after := time.Now().UTC()
	if report.Requests != 0 || report.EstimatedSpendUSD != 0 || report.UnknownPricingRequests != 0 {
		t.Fatalf("empty report should have no activity: %#v", report)
	}
	if report.Filter.Until.Before(before) || report.Filter.Until.After(after.Add(time.Second)) {
		t.Fatalf("default until = %s, want current time", report.Filter.Until)
	}
	if delta := report.Filter.Until.Sub(report.Filter.From); delta < 30*24*time.Hour-time.Second || delta > 30*24*time.Hour+time.Second {
		t.Fatalf("default report range = %s, want 30 days", delta)
	}
	if repository.filter.Limit != maxUsageReportRecords+1 {
		t.Fatalf("default report query limit = %d", repository.filter.Limit)
	}
}

func TestGetUsageReportRejectsInvalidOrUnboundedFilters(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	repository := &engineUsageRepository{}
	setUsageCostService(runtime, repository, nil)
	now := time.Now().UTC()
	tests := []struct {
		name   string
		filter engine.UsageReportFilter
	}{
		{name: "only from", filter: engine.UsageReportFilter{From: now.Add(-time.Hour)}},
		{name: "only until", filter: engine.UsageReportFilter{Until: now}},
		{name: "reversed range", filter: engine.UsageReportFilter{From: now, Until: now.Add(-time.Hour)}},
		{name: "range too long", filter: engine.UsageReportFilter{From: now.Add(-367 * 24 * time.Hour), Until: now}},
		{name: "invalid session", filter: engine.UsageReportFilter{SessionID: "../outside"}},
		{name: "control character", filter: engine.UsageReportFilter{TaskID: "task\nsecret"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.GetUsageReport(context.Background(), test.filter)
			if !engine.IsCode(err, engine.CodeInvalidArgument) {
				t.Fatalf("GetUsageReport() error = %v, want invalid_argument", err)
			}
		})
	}
	if repository.filter.Limit != 0 {
		t.Fatalf("invalid filters reached repository query: %#v", repository.filter)
	}
}

func TestGetUsageReportRejectsPeriodsOverRecordLimit(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	records := make([]usage.Record, maxUsageReportRecords+1)
	for i := range records {
		records[i] = usage.Record{
			Provider: "openai", Model: "model", CreatedAt: time.Now().UTC(),
			PricingStatus: usage.PricingUnknown,
		}
	}
	repository := &engineUsageRepository{records: records}
	setUsageCostService(runtime, repository, nil)

	_, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("oversized report error = %v, want failed_precondition", err)
	}
}

func TestUsageReportingReturnsUnavailableWhenStorageIsMissing(t *testing.T) {
	service, _, _ := newEngineServiceFixture(t, false, nil)
	for name, call := range map[string]func() error{
		"report": func() error {
			_, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{})
			return err
		},
		"export": func() error {
			_, err := service.ExportUsageCSV(context.Background(), engine.UsageReportFilter{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); !engine.IsCode(err, engine.CodeUnavailable) {
				t.Fatalf("usage operation error = %v, want unavailable", err)
			}
		})
	}
}

func TestExportUsageCSVReturnsBoundedContentWithoutFilesystemPathOrConversationData(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	now := time.Now().UTC()
	amount := 0.0001
	repository := &engineUsageRepository{records: []usage.Record{{
		ID: "usage-row", Provider: "openai", Model: "gpt-export", SessionID: runtime.SessionID,
		TaskID: "task-export", RunID: "run-export", Attempt: 2,
		EstimatedCostUSD: &amount, Currency: usage.CurrencyUSD, PricingStatus: usage.PricingPriced,
		PricingVersion: "pricing-v1", InputRatePerMillion: 1.25, OutputRatePerMillion: 3.5,
		Succeeded: true, ErrorType: "*errors.errorString", DurationMillis: 24,
		ModelUsage: usage.ModelUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
		CreatedAt:  now.Add(-time.Minute),
	}}}
	setUsageCostService(runtime, repository, nil)

	export, err := service.ExportUsageCSV(context.Background(), engine.UsageReportFilter{
		From: now.Add(-time.Hour), Until: now,
	})
	if err != nil {
		t.Fatalf("ExportUsageCSV() error = %v", err)
	}
	if export.RecordCount != 1 || export.SizeBytes != len(export.Content) || export.SizeBytes > maxUsageCSVBytes {
		t.Fatalf("CSV export metadata = %#v", export)
	}
	if export.ContentType != "text/csv; charset=utf-8" || !strings.HasPrefix(export.Filename, "coder-usage-") ||
		!strings.HasSuffix(export.Filename, ".csv") || strings.Contains(export.Filename, "/") || strings.Contains(export.Filename, "\\") {
		t.Fatalf("unsafe export metadata = %#v", export)
	}
	for _, required := range []string{"estimated_cost_usd", "input_rate_per_million", "gpt-export", "0.0001", "*errors.errorString"} {
		if !strings.Contains(export.Content, required) {
			t.Errorf("CSV is missing %q: %s", required, export.Content)
		}
	}
	for _, forbidden := range []string{"prompt-content", "assistant-response", "raw-tool-argument", "secret-token", "file_path"} {
		if strings.Contains(export.Content, forbidden) {
			t.Errorf("CSV contains forbidden content %q", forbidden)
		}
	}
	encoded, err := json.Marshal(export)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"path":`) ||
		(runtime.ConfigPath != "" && strings.Contains(string(encoded), runtime.ConfigPath)) {
		t.Fatalf("CSV export DTO leaked a filesystem path: %s", encoded)
	}
}

func TestExportUsageCSVRejectsRecordAndByteLimits(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	now := time.Now().UTC()
	records := make([]usage.Record, maxUsageReportRecords+1)
	for i := range records {
		records[i] = usage.Record{
			Provider: "openai", Model: "model", CreatedAt: now,
		}
	}
	repository := &engineUsageRepository{records: records}
	setUsageCostService(runtime, repository, nil)
	_, err := service.ExportUsageCSV(context.Background(), engine.UsageReportFilter{})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("record limit error = %v, want failed_precondition", err)
	}

	oversized := &engineUsageRepository{records: []usage.Record{{
		Provider: "openai", Model: strings.Repeat("x", maxUsageCSVBytes+1), CreatedAt: now,
	}}}
	setUsageCostService(runtime, oversized, nil)
	_, err = service.ExportUsageCSV(context.Background(), engine.UsageReportFilter{})
	if !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("byte limit error = %v, want failed_precondition", err)
	}
}

func TestGetUsageReportBoundsAggregateCountAndLabels(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	records := make([]usage.Record, maxUsageAggregateEntries+5)
	for i := range records {
		records[i] = usage.Record{
			Provider: "openai", Model: "model",
			SessionID: fmt.Sprintf("%024x", i+1),
			TaskID:    fmt.Sprintf("task-%03d-%s", i, strings.Repeat("x", 20)),
			CreatedAt: time.Now().UTC(),
		}
	}
	records = append(records, usage.Record{
		Provider: "openai", Model: "model",
		SessionID: runtime.SessionID,
		TaskID:    "!" + strings.Repeat("t", 700),
		CreatedAt: time.Now().UTC(),
	})
	setUsageCostService(runtime, &engineUsageRepository{records: records}, nil)

	report, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{})
	if err != nil {
		t.Fatalf("GetUsageReport() error = %v", err)
	}
	if len(report.BySession) != maxUsageAggregateEntries || !report.BySessionTruncated {
		t.Fatalf("session aggregate count=%d truncated=%t", len(report.BySession), report.BySessionTruncated)
	}
	if len(report.ByTask) != maxUsageAggregateEntries || !report.ByTaskTruncated {
		t.Fatalf("task aggregate count=%d truncated=%t", len(report.ByTask), report.ByTaskTruncated)
	}
	for _, aggregate := range report.ByTask {
		if len(aggregate.Key) > 128 {
			t.Fatalf("task aggregate label has %d bytes, maximum 128", len(aggregate.Key))
		}
	}
}

func TestGetUsageReportMaximumSnapshotFitsSidecarFrame(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	now := time.Now().UTC()
	records := make([]usage.Record, maxUsageReportRecords)
	for i := range records {
		records[i] = usage.Record{
			Provider:      "provider-" + strings.Repeat("p", 120),
			Model:         fmt.Sprintf("model-%05d-%s", i, strings.Repeat("m", 240)),
			SessionID:     fmt.Sprintf("%024x", i+1),
			TaskID:        fmt.Sprintf("task-%05d-%s", i, strings.Repeat("t", 240)),
			CreatedAt:     now.Add(-time.Duration(i%366)*24*time.Hour - time.Second),
			PricingStatus: usage.PricingUnknown,
		}
	}
	setUsageCostService(runtime, &engineUsageRepository{records: records}, nil)

	report, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{
		From: now.Add(-366 * 24 * time.Hour), Until: now,
	})
	if err != nil {
		t.Fatalf("GetUsageReport() error = %v", err)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) >= 1<<20 {
		t.Fatalf("maximum usage report is %d bytes, must fit in a 1 MiB sidecar frame", len(encoded))
	}
	if report.Requests != maxUsageReportRecords || len(report.ByDay) > maxUsageDayEntries ||
		len(report.BySession) > maxUsageAggregateEntries || len(report.ByTask) > maxUsageAggregateEntries ||
		len(report.ByModel) > maxUsageAggregateEntries {
		t.Fatalf("report exceeded its declared bounds: rows=%d day=%d sessions=%d tasks=%d models=%d",
			report.Requests, len(report.ByDay), len(report.BySession), len(report.ByTask), len(report.ByModel))
	}
}

func TestUsageReportMapsStorageFailureToUnavailable(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, false, nil)
	repository := &engineUsageRepository{queryErr: errors.New("private database diagnostic")}
	setUsageCostService(runtime, repository, nil)
	_, err := service.GetUsageReport(context.Background(), engine.UsageReportFilter{})
	if !engine.IsCode(err, engine.CodeUnavailable) || strings.Contains(err.Error(), "private database diagnostic") {
		t.Fatalf("storage error = %v, want safe unavailable error", err)
	}
}

func TestSessionRecoverySnapshotReturnsFrontierAndAvailableActions(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, true, nil)
	service.setRecovery(runtime.SessionID, engine.SessionRecovery{
		State:              engine.RecoveryStateRecovered,
		UncertainToolNames: []string{"run_command"},
		Warnings:           []string{"A command outcome remains unknown."},
		Frontier: &engine.RecoveryFrontier{
			JournalCursor: 17, SessionState: "idle", RunID: "run-17",
			PendingInputCount: 2, CheckpointSelectionSupported: false,
			CheckpointSelectionReason: noSelectableCheckpointReason,
		},
	})
	snapshot, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{
		SessionID: runtime.SessionID,
	})
	if err != nil {
		t.Fatalf("GetSessionRecoverySnapshot() error = %v", err)
	}
	if snapshot.Recovery.Frontier == nil || snapshot.Recovery.Frontier.JournalCursor != 17 ||
		snapshot.Recovery.Frontier.PendingInputCount != 2 ||
		snapshot.Recovery.Frontier.CheckpointSelectionSupported {
		t.Fatalf("recovery frontier = %#v", snapshot.Recovery.Frontier)
	}
	if got := snapshot.Recovery.AvailableActions; len(got) != 2 ||
		got[0] != engine.RecoveryActionContinueSession || got[1] != engine.RecoveryActionInspectOnly {
		t.Fatalf("available actions = %#v", got)
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"payload", "messages", "prompt", "arguments"} {
		if strings.Contains(strings.ToLower(string(encoded)), forbidden) {
			t.Fatalf("recovery snapshot exposed %q: %s", forbidden, encoded)
		}
	}
}

func TestAvailableRecoveryActionsRespectDurableOperationState(t *testing.T) {
	cases := []struct {
		name         string
		sessionState engine.SessionState
		opState      engine.OperationState
		recovery     engine.RecoveryState
		want         []engine.RecoveryAction
	}{
		{name: "active operation waits", sessionState: engine.SessionStateActive, opState: engine.OperationStateRunning, recovery: engine.RecoveryStateUnknown, want: []engine.RecoveryAction{engine.RecoveryActionWaitForOperation}},
		{name: "active operation reconciles", sessionState: engine.SessionStateActive, opState: engine.OperationStateNeedsReconciliation, recovery: engine.RecoveryStateUnknown, want: []engine.RecoveryAction{engine.RecoveryActionReconcileOperation}},
		{name: "inactive operation resumes through recovery", sessionState: engine.SessionStateInactive, opState: engine.OperationStateNeedsReconciliation, recovery: engine.RecoveryStateUnknown, want: []engine.RecoveryAction{engine.RecoveryActionResumeSession}},
		{name: "needs attention is inspect only", sessionState: engine.SessionStateActive, opState: engine.OperationStateInterrupted, recovery: engine.RecoveryStateNeedsAttention, want: []engine.RecoveryAction{engine.RecoveryActionInspectOnly}},
		{name: "inactive needs attention can load session for inspection", sessionState: engine.SessionStateInactive, opState: engine.OperationStateInterrupted, recovery: engine.RecoveryStateNeedsAttention, want: []engine.RecoveryAction{engine.RecoveryActionResumeSession, engine.RecoveryActionInspectOnly}},
		{name: "unknown inactive session resumes", sessionState: engine.SessionStateInactive, recovery: engine.RecoveryStateUnknown, want: []engine.RecoveryAction{engine.RecoveryActionResumeSession}},
		{name: "clean active session continues", sessionState: engine.SessionStateActive, recovery: engine.RecoveryStateClean, want: []engine.RecoveryAction{engine.RecoveryActionContinueSession}},
		{name: "recovered session can continue or inspect", sessionState: engine.SessionStateActive, recovery: engine.RecoveryStateRecovered, want: []engine.RecoveryAction{engine.RecoveryActionContinueSession, engine.RecoveryActionInspectOnly}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := engine.Session{State: tc.sessionState}
			if tc.opState != "" {
				value.LastOperation = &engine.SessionOperationSnapshot{State: tc.opState}
			}
			got := availableRecoveryActions(value, engine.SessionRecovery{State: tc.recovery})
			if len(got) != len(tc.want) {
				t.Fatalf("actions = %#v, want %#v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("actions = %#v, want %#v", got, tc.want)
				}
			}
		})
	}
}

func TestSubmittingAfterRecoveryDoesNotRetainPreviousFrontier(t *testing.T) {
	service, runtime, _ := newEngineServiceFixture(t, true, nil)
	service.setRecovery(runtime.SessionID, engine.SessionRecovery{
		State:              engine.RecoveryStateRecovered,
		UncertainToolNames: []string{"run_command"},
		Frontier:           &engine.RecoveryFrontier{JournalCursor: 33, SessionState: "idle", RunID: "old-run"},
	})
	operation, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID: runtime.SessionID, IdempotencyKey: "continue-after-recovery", Prompt: "Continue after reviewing the unknown effect",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() error = %v", err)
	}
	snapshot, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{
		SessionID: runtime.SessionID,
	})
	if err != nil {
		t.Fatalf("GetSessionRecoverySnapshot() error = %v", err)
	}
	if snapshot.Recovery.Frontier != nil || len(snapshot.Recovery.UncertainToolNames) != 0 {
		t.Fatalf("new operation retained prior recovery data: %#v", snapshot.Recovery)
	}
	if len(snapshot.Recovery.AvailableActions) != 1 ||
		snapshot.Recovery.AvailableActions[0] != engine.RecoveryActionWaitForOperation {
		t.Fatalf("available actions while new operation is active = %#v", snapshot.Recovery.AvailableActions)
	}
	if _, err := service.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: operation.ID}); err != nil {
		t.Fatalf("CancelOperation() cleanup error = %v", err)
	}
}

func saveServiceTestCheckpoint(t *testing.T, store *session.Store, sessionID, operationID string) session.CheckpointSummary {
	t.Helper()
	if err := store.Append(sessionID, session.Record{Type: "user", Content: "Review the saved state"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(sessionID, session.Record{Type: "assistant", Content: "The saved state is ready.", Status: "complete"}); err != nil {
		t.Fatal(err)
	}
	history, err := agentic.NewHistory(
		agentic.NewTextMessage(agentic.RoleUser, "Review the saved state"),
		agentic.NewTextMessage(agentic.RoleAssistant, "The saved state is ready."),
	).SaveJSON()
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := store.SaveCheckpoint(sessionID, operationID, history, 123, 2)
	if err != nil {
		t.Fatalf("SaveCheckpoint() error = %v", err)
	}
	return checkpoint
}

func TestEngineServiceListsRestoresAndRequiresReviewOfConversationCheckpoint(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, true, nil)
	checkpoint := saveServiceTestCheckpoint(t, store, runtime.SessionID, "op_checkpoint_1")

	listed, err := service.ListSessionCheckpoints(context.Background(), engine.ListSessionCheckpointsRequest{
		SessionID: runtime.SessionID,
	})
	if err != nil {
		t.Fatalf("ListSessionCheckpoints() error = %v", err)
	}
	if listed.SessionID != runtime.SessionID || len(listed.Checkpoints) != 1 ||
		listed.Checkpoints[0].ID != checkpoint.ID {
		t.Fatalf("checkpoint list = %#v", listed)
	}

	restored, err := service.RestoreSessionCheckpoint(context.Background(), engine.RestoreSessionCheckpointRequest{
		SessionID:    runtime.SessionID,
		CheckpointID: checkpoint.ID,
	})
	if err != nil {
		t.Fatalf("RestoreSessionCheckpoint() error = %v", err)
	}
	if restored.Checkpoint.ID != checkpoint.ID || len(restored.Transcript) != 2 ||
		restored.Transcript[0].Content != "Review the saved state" ||
		restored.Recovery.State != engine.RecoveryStateRecovered ||
		!restored.Recovery.RequiresReview ||
		restored.Recovery.RestoredCheckpointID != checkpoint.ID {
		t.Fatalf("restored checkpoint response = %#v", restored)
	}
	if restored.Session.LastOperation != nil {
		t.Fatalf("abandoned operation was incorrectly attached to restored conversation: %#v", restored.Session.LastOperation)
	}
	conversationID, err := store.LoadConversationID(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if conversationID == runtime.SessionID {
		t.Fatal("checkpoint restore must fork a new Agentic conversation generation")
	}
	loadedHistory, err := store.LoadHistory(runtime.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(loadedHistory) == 0 {
		t.Fatal("restored conversation history was not seeded")
	}

	if _, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "before-review",
		Prompt:         "Continue before review",
	}); err == nil {
		t.Fatal("expected prompt submission to be blocked until checkpoint review")
	} else {
		var serviceErr *engine.ServiceError
		if !errors.As(err, &serviceErr) || serviceErr.Code != engine.CodeFailedPrecondition {
			t.Fatalf("pre-review submit error = %v", err)
		}
	}

	acknowledged, err := service.AcknowledgeSessionCheckpointReview(context.Background(), engine.AcknowledgeSessionCheckpointReviewRequest{
		SessionID:    runtime.SessionID,
		CheckpointID: checkpoint.ID,
	})
	if err != nil {
		t.Fatalf("AcknowledgeSessionCheckpointReview() error = %v", err)
	}
	if acknowledged.RequiresReview || acknowledged.RestoredCheckpointID != checkpoint.ID ||
		!containsRecoveryAction(acknowledged.AvailableActions, engine.RecoveryActionContinueSession) {
		t.Fatalf("acknowledged recovery state = %#v", acknowledged)
	}

	accepted, err := service.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "after-review",
		Prompt:         "Continue after reviewing workspace state",
	})
	if err != nil {
		t.Fatalf("SubmitOperation() after checkpoint review error = %v", err)
	}
	if accepted.SessionID != runtime.SessionID {
		t.Fatalf("accepted operation = %#v", accepted)
	}
	if _, err := runtime.Operations.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: accepted.ID}); err != nil {
		t.Fatalf("cancel test operation: %v", err)
	}

	snapshot, err := service.GetSessionRecoverySnapshot(context.Background(), engine.GetSessionRecoverySnapshotRequest{
		SessionID: runtime.SessionID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Recovery.RestoredCheckpointID != "" || snapshot.Recovery.RequiresReview {
		t.Fatalf("new accepted operation retained checkpoint review state: %#v", snapshot.Recovery)
	}
}

func TestEngineServiceRestoreRejectsStaleAndActiveOperationStates(t *testing.T) {
	service, runtime, store := newEngineServiceFixture(t, true, nil)
	checkpoint := saveServiceTestCheckpoint(t, store, runtime.SessionID, "op_checkpoint_1")

	_, err := service.RestoreSessionCheckpoint(context.Background(), engine.RestoreSessionCheckpointRequest{
		SessionID:               runtime.SessionID,
		CheckpointID:            checkpoint.ID,
		ExpectedLastOperationID: "op_stale",
	})
	var serviceErr *engine.ServiceError
	if !errors.As(err, &serviceErr) || serviceErr.Code != engine.CodeConflict {
		t.Fatalf("stale checkpoint restore error = %v, want CodeConflict", err)
	}

	active, err := runtime.Operations.SubmitOperation(context.Background(), engine.SubmitOperationRequest{
		SessionID:      runtime.SessionID,
		IdempotencyKey: "active-before-restore",
		Prompt:         "This operation must finish before restoring",
	})
	if err != nil {
		t.Fatalf("create active operation fixture: %v", err)
	}
	_, err = service.RestoreSessionCheckpoint(context.Background(), engine.RestoreSessionCheckpointRequest{
		SessionID:               runtime.SessionID,
		CheckpointID:            checkpoint.ID,
		ExpectedLastOperationID: active.ID,
	})
	if !errors.As(err, &serviceErr) || serviceErr.Code != engine.CodeConflict {
		t.Fatalf("active operation checkpoint restore error = %v, want CodeConflict", err)
	}
	if _, err := runtime.Operations.CancelOperation(context.Background(), engine.CancelOperationRequest{OperationID: active.ID}); err != nil {
		t.Fatalf("cancel active operation fixture: %v", err)
	}
}

func containsRecoveryAction(actions []engine.RecoveryAction, wanted engine.RecoveryAction) bool {
	for _, action := range actions {
		if action == wanted {
			return true
		}
	}
	return false
}

func TestValidateFailedOperationRetryRequiresLatestRetryableMatchingPrompt(t *testing.T) {
	request := engine.SubmitOperationRequest{
		SessionID:          "0123456789abcdef01234567",
		IdempotencyKey:     "retry-attempt",
		Prompt:             "Read dashboard API contract",
		RetryOfOperationID: "op-failed",
	}
	latest := &engine.Operation{
		ID:        "op-failed",
		SessionID: request.SessionID,
		State:     engine.OperationStateFailed,
		Failure:   engine.NewServiceError(engine.CodeUnavailable, "temporary provider failure", true, nil),
	}
	transcript := session.Transcript{
		Records: []session.Record{
			{Type: "user", Content: request.Prompt},
		},
	}
	if err := validateFailedOperationRetry(request, latest, transcript); err != nil {
		t.Fatalf("valid retry rejected: %v", err)
	}

	wrongPrompt := transcript
	wrongPrompt.Records = []session.Record{{Type: "user", Content: "different prompt"}}
	if err := validateFailedOperationRetry(request, latest, wrongPrompt); !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("mismatched prompt error = %v, want failed_precondition", err)
	}

	notLatest := *latest
	notLatest.ID = "op-newer"
	if err := validateFailedOperationRetry(request, &notLatest, transcript); !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("stale retry source error = %v, want failed_precondition", err)
	}

	notRetryable := *latest
	notRetryable.Failure = engine.NewServiceError(engine.CodeFailedPrecondition, "unsafe", false, nil)
	if err := validateFailedOperationRetry(request, &notRetryable, transcript); !engine.IsCode(err, engine.CodeFailedPrecondition) {
		t.Fatalf("non-retryable source error = %v, want failed_precondition", err)
	}
}
