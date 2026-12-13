package runtime

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	agentic "github.com/regularkevvv/agentic"

	activityevents "github.com/ubpat16/coder/internal/activity"
	"github.com/ubpat16/coder/internal/config"
	"github.com/ubpat16/coder/internal/cost"
	"github.com/ubpat16/coder/internal/engine"
	"github.com/ubpat16/coder/internal/model"
	"github.com/ubpat16/coder/internal/session"
	"github.com/ubpat16/coder/internal/usage"
)

// engineService combines the durable session store and operation manager into
// the transport-neutral contract consumed by desktop and terminal hosts.
type engineService struct {
	runtime *Runtime

	mu                sync.RWMutex
	sessionMu         sync.Mutex
	state             engine.ServiceState
	startedAt         time.Time
	recoveryBySession map[string]engine.SessionRecovery

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

var _ engine.EngineService = (*engineService)(nil)

func newEngineService(runtime *Runtime) *engineService {
	service := &engineService{
		runtime:           runtime,
		state:             engine.ServiceStateReady,
		startedAt:         time.Now().UTC(),
		recoveryBySession: make(map[string]engine.SessionRecovery),
		closeDone:         make(chan struct{}),
	}
	// A session created during this process has no pre-existing execution
	// frontier to recover. A session discovered at startup remains unknown until
	// the host explicitly resumes it.
	if runtime != nil && runtime.SessionID != "" && !runtime.HasActiveSession {
		service.recoveryBySession[runtime.SessionID] = engine.SessionRecovery{
			State:       engine.RecoveryStateClean,
			RecoveredAt: service.startedAt,
		}
	}
	return service
}

// Start is idempotent because Runtime.New performs all required initialization.
func (s *engineService) Start(ctx context.Context) error {
	if err := requestContextError(ctx); err != nil {
		return err
	}
	s.mu.RLock()
	state := s.state
	s.mu.RUnlock()
	if state == engine.ServiceStateReady {
		return nil
	}
	return engine.NewServiceError(engine.CodeUnavailable, "engine service is not available", true, nil)
}

func (s *engineService) Health(ctx context.Context) (engine.HealthSnapshot, error) {
	if err := requestContextError(ctx); err != nil {
		return engine.HealthSnapshot{}, err
	}
	s.mu.RLock()
	state, startedAt := s.state, s.startedAt
	s.mu.RUnlock()

	snapshot := engine.HealthSnapshot{State: state, StartedAt: startedAt}
	if s.runtime != nil {
		snapshot.Version = s.runtime.Version
		if s.runtime.Workspace != nil {
			snapshot.Workspace = s.runtime.Workspace.Root
		}
		if s.runtime.Operations != nil {
			snapshot.ActiveOperationCount = s.runtime.Operations.ActiveOperationCount()
		}
	}
	return snapshot, nil
}

func (s *engineService) ListSessions(ctx context.Context) ([]engine.Session, error) {
	if err := s.requireReady(ctx); err != nil {
		return nil, err
	}
	summaries, err := s.runtime.Sessions.List()
	if err != nil {
		return nil, engine.NewServiceError(engine.CodeUnavailable, "could not list workspace sessions", true, err)
	}
	sessions := make([]engine.Session, 0, len(summaries))
	for _, summary := range summaries {
		if err := requestContextError(ctx); err != nil {
			return nil, err
		}
		value, err := s.sessionFromSummary(ctx, summary)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, value)
	}
	return sessions, nil
}

func (s *engineService) GetSessionRecoverySnapshot(
	ctx context.Context,
	request engine.GetSessionRecoverySnapshotRequest,
) (engine.SessionRecoverySnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.SessionRecoverySnapshot{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.SessionRecoverySnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	summary, err := s.findSession(request.SessionID)
	if err != nil {
		return engine.SessionRecoverySnapshot{}, err
	}
	value, err := s.sessionFromSummary(ctx, summary)
	if err != nil {
		return engine.SessionRecoverySnapshot{}, err
	}
	recovery := s.recoveryForSession(value.ID, value.LastOperation)
	var recoveryErr error
	recovery, recoveryErr = s.applyCheckpointRestoreState(value.ID, value.LastOperation, recovery)
	if recoveryErr != nil {
		return engine.SessionRecoverySnapshot{}, mapSessionStoreError("could not load checkpoint review state", recoveryErr)
	}
	recovery.AvailableActions = availableRecoveryActions(value, recovery)
	return engine.SessionRecoverySnapshot{
		Session:  value,
		Recovery: recovery,
	}, nil
}

const maxSessionCheckpointResults = 50

func (s *engineService) ListSessionCheckpoints(
	ctx context.Context,
	request engine.ListSessionCheckpointsRequest,
) (engine.ListSessionCheckpointsResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ListSessionCheckpointsResult{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.ListSessionCheckpointsResult{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.ListSessionCheckpointsResult{}, err
	}
	stored, err := s.runtime.Sessions.ListCheckpoints(request.SessionID)
	if err != nil {
		return engine.ListSessionCheckpointsResult{}, mapSessionStoreError("could not list conversation checkpoints", err)
	}
	result := engine.ListSessionCheckpointsResult{SessionID: request.SessionID}
	if len(stored) > maxSessionCheckpointResults {
		result.HasMore = true
		stored = stored[:maxSessionCheckpointResults]
	}
	result.Checkpoints = make([]engine.SessionCheckpoint, 0, len(stored))
	for _, value := range stored {
		result.Checkpoints = append(result.Checkpoints, engine.SessionCheckpoint{
			ID:                 value.ID,
			SessionID:          value.SessionID,
			OperationID:        value.OperationID,
			CreatedAt:          value.CreatedAt,
			JournalCursor:      value.JournalCursor,
			MessageCount:       value.MessageCount,
			TranscriptMessages: value.TranscriptMessages,
		})
	}
	return result, nil
}

func (s *engineService) RestoreSessionCheckpoint(
	ctx context.Context,
	request engine.RestoreSessionCheckpointRequest,
) (engine.RestoreSessionCheckpointResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if !validCheckpointID(request.CheckpointID) {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "checkpoint ID is invalid", false, nil)
	}
	if request.ExpectedLastOperationID != "" {
		if err := validateOperationIDForCheckpoint(request.ExpectedLastOperationID); err != nil {
			return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
		}
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	latest, err := s.runtime.Operations.LatestOperationForSession(ctx, request.SessionID)
	if err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	latestOperationID := ""
	if latest != nil {
		latestOperationID = latest.ID
	}
	if latestOperationID != request.ExpectedLastOperationID {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeConflict, "session operation state changed; refresh checkpoints before restoring", false, nil)
	}
	if latest != nil && (latest.State == engine.OperationStateQueued ||
		latest.State == engine.OperationStateRunning ||
		latest.State == engine.OperationStateAwaitingApproval ||
		latest.State == engine.OperationStateCancelling) {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeConflict, "an active operation must finish before a checkpoint can be restored", false, nil)
	}

	checkpoint, err := s.runtime.Sessions.LoadCheckpoint(request.SessionID, request.CheckpointID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeNotFound, "conversation checkpoint was not found", false, err)
		}
		return engine.RestoreSessionCheckpointResult{}, mapSessionStoreError("could not load conversation checkpoint", err)
	}
	if _, err := agentic.LoadHistory(checkpoint.History); err != nil {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeFailedPrecondition, "conversation checkpoint history is not valid for this engine version", false, err)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}

	conversationID, err := s.runtime.Sessions.LoadConversationID(request.SessionID)
	if err != nil {
		return engine.RestoreSessionCheckpointResult{}, mapSessionStoreError("could not load current conversation generation", err)
	}
	if err := s.runtime.agentProvider.CloseSession(ctx, conversationID); err != nil {
		return engine.RestoreSessionCheckpointResult{}, engine.NewServiceError(engine.CodeUnavailable, "could not release the current conversation generation", true, err)
	}
	newConversationID, restored, err := s.runtime.Sessions.RestoreConversation(
		request.SessionID,
		request.CheckpointID,
		latestOperationID,
	)
	if err != nil {
		return engine.RestoreSessionCheckpointResult{}, mapSessionStoreError("could not fork the selected conversation checkpoint", err)
	}
	_ = newConversationID // The durable store is now authoritative for this generation.

	if latest != nil && (latest.State == engine.OperationStateNeedsReconciliation ||
		(latest.State == engine.OperationStateInterrupted &&
			(latest.Reconciliation == nil || latest.Reconciliation.State == engine.RecoveryStateNeedsAttention))) {
		resolved, resolveErr := s.runtime.Operations.ResolveInterruptedOperationFromCheckpoint(ctx, latest.ID)
		if resolveErr != nil {
			return engine.RestoreSessionCheckpointResult{}, resolveErr
		}
		latest = &resolved
	}
	if err := s.runtime.Sessions.MarkActive(request.SessionID); err != nil {
		return engine.RestoreSessionCheckpointResult{}, mapSessionStoreError("could not activate restored session", err)
	}

	// Once the durable restore marker and operation transition are committed,
	// return the result even if the caller's context is cancelled. Reporting a
	// cancellation after commit would make a successful fork look uncertain.
	s.runtime.SessionID = request.SessionID
	s.runtime.HasActiveSession = true
	recovery := engine.SessionRecovery{
		State:                engine.RecoveryStateRecovered,
		RecoveredAt:          time.Now().UTC(),
		RequiresReview:       true,
		RestoredCheckpointID: request.CheckpointID,
		Warnings: []string{
			"The conversation was forked from the selected checkpoint. Workspace files, Git changes and external side effects were not rolled back; inspect them before continuing.",
		},
		AvailableActions: []engine.RecoveryAction{engine.RecoveryActionInspectOnly},
	}
	if latest != nil && latest.Reconciliation != nil {
		recovery.UncertainToolNames = append([]string(nil), latest.Reconciliation.UncertainToolNames...)
		for _, warning := range latest.Reconciliation.Warnings {
			recovery.Warnings = appendUniqueRecoveryWarning(recovery.Warnings, warning)
		}
	}
	s.setRecovery(request.SessionID, recovery)

	updatedSummary, err := s.findSession(request.SessionID)
	if err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	value, err := s.sessionFromSummary(ctx, updatedSummary)
	if err != nil {
		return engine.RestoreSessionCheckpointResult{}, err
	}
	entries := transcriptEntries(restored.Transcript)
	return engine.RestoreSessionCheckpointResult{
		Session:    value,
		Transcript: entries,
		Recovery:   cloneSessionRecovery(recovery),
		Checkpoint: engine.SessionCheckpoint{
			ID:                 restored.Summary.ID,
			SessionID:          restored.Summary.SessionID,
			OperationID:        restored.Summary.OperationID,
			CreatedAt:          restored.Summary.CreatedAt,
			JournalCursor:      restored.Summary.JournalCursor,
			MessageCount:       restored.Summary.MessageCount,
			TranscriptMessages: restored.Summary.TranscriptMessages,
		},
	}, nil
}

func (s *engineService) AcknowledgeSessionCheckpointReview(
	ctx context.Context,
	request engine.AcknowledgeSessionCheckpointReviewRequest,
) (engine.SessionRecovery, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.SessionRecovery{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.SessionRecovery{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	if !validCheckpointID(request.CheckpointID) {
		return engine.SessionRecovery{}, engine.NewServiceError(engine.CodeInvalidArgument, "checkpoint ID is invalid", false, nil)
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.SessionRecovery{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.SessionRecovery{}, err
	}
	latest, err := s.runtime.Operations.LatestOperationForSession(ctx, request.SessionID)
	if err != nil {
		return engine.SessionRecovery{}, err
	}
	latestOperationID := ""
	if latest != nil {
		latestOperationID = latest.ID
	}
	state, err := s.runtime.Sessions.CheckpointRestoreState(request.SessionID)
	if err != nil {
		return engine.SessionRecovery{}, mapSessionStoreError("could not load checkpoint review state", err)
	}
	if state.CheckpointID != request.CheckpointID || state.OperationID != latestOperationID {
		return engine.SessionRecovery{}, engine.NewServiceError(engine.CodeConflict, "checkpoint review is stale or no longer belongs to the current conversation", false, nil)
	}
	if err := s.runtime.Sessions.AcknowledgeCheckpointReview(request.SessionID, request.CheckpointID, latestOperationID); err != nil {
		return engine.SessionRecovery{}, mapSessionStoreError("could not persist checkpoint review acknowledgement", err)
	}
	summary, err := s.findSession(request.SessionID)
	if err != nil {
		return engine.SessionRecovery{}, err
	}
	value, err := s.sessionFromSummary(ctx, summary)
	if err != nil {
		return engine.SessionRecovery{}, err
	}
	recovery := s.recoveryForSession(request.SessionID, sessionOperationSnapshot(latest))
	recovery, err = s.applyCheckpointRestoreState(request.SessionID, value.LastOperation, recovery)
	if err != nil {
		return engine.SessionRecovery{}, mapSessionStoreError("could not refresh checkpoint review state", err)
	}
	recovery.AvailableActions = availableRecoveryActions(value, recovery)
	s.setRecovery(request.SessionID, recovery)
	return cloneSessionRecovery(recovery), nil
}

func validCheckpointID(value string) bool {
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

func validateOperationIDForCheckpoint(value string) error {
	if strings.TrimSpace(value) == "" || len(value) > 128 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return fmt.Errorf("operation ID is invalid")
	}
	return nil
}

func transcriptEntries(transcript session.Transcript) []engine.TranscriptEntry {
	entries := make([]engine.TranscriptEntry, 0, len(transcript.Records))
	for _, record := range transcript.Records {
		var role engine.TranscriptRole
		switch record.Type {
		case "user":
			role = engine.TranscriptRoleUser
		case "assistant":
			role = engine.TranscriptRoleAssistant
		default:
			continue
		}
		entries = append(entries, engine.TranscriptEntry{
			Role:      role,
			Content:   record.Content,
			CreatedAt: record.CreatedAt,
		})
	}
	return entries
}

func appendUniqueRecoveryWarning(warnings []string, value string) []string {
	for _, existing := range warnings {
		if existing == value {
			return warnings
		}
	}
	return append(warnings, value)
}

func (s *engineService) CreateSession(
	ctx context.Context,
	request engine.CreateSessionRequest,
) (engine.Session, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.Session{}, err
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.Session{}, err
	}

	model := strings.TrimSpace(request.Model)
	if model == "" {
		model = strings.TrimSpace(s.runtime.Config.Model.Provider + "/" + s.runtime.Config.Model.Model)
	}
	if model == "" {
		return engine.Session{}, engine.NewServiceError(engine.CodeFailedPrecondition, "no default model is configured", false, nil)
	}
	id, err := s.runtime.Sessions.New(model)
	if err != nil {
		return engine.Session{}, engine.NewServiceError(engine.CodeUnavailable, "could not create session", true, err)
	}
	now := time.Now().UTC()
	s.setRecovery(id, engine.SessionRecovery{State: engine.RecoveryStateClean, RecoveredAt: now})
	s.runtime.SessionID = id
	s.runtime.HasActiveSession = true
	summary, err := s.findSession(id)
	if err != nil {
		return engine.Session{}, err
	}
	return s.sessionFromSummary(ctx, summary)
}

func (s *engineService) ResumeSession(
	ctx context.Context,
	request engine.ResumeSessionRequest,
) (engine.ResumeSessionResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ResumeSessionResult{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.ResumeSessionResult{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.ResumeSessionResult{}, err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return engine.ResumeSessionResult{}, err
	}

	recovery := engine.SessionRecovery{State: engine.RecoveryStateUnknown}
	latest, err := s.runtime.Operations.LatestOperationForSession(ctx, request.SessionID)
	if err != nil {
		return engine.ResumeSessionResult{}, err
	}
	reconciledOperation := false
	if latest != nil {
		switch latest.State {
		case engine.OperationStateQueued, engine.OperationStateRunning,
			engine.OperationStateAwaitingApproval, engine.OperationStateCancelling:
			return engine.ResumeSessionResult{}, engine.NewServiceError(
				engine.CodeConflict,
				"session still has an operation running in this engine process",
				false,
				nil,
			)
		case engine.OperationStateNeedsReconciliation:
			if latest.Reconciliation != nil && latest.Reconciliation.State == engine.RecoveryStateNeedsAttention {
				recovery = recoveryFromOperation(latest)
				reconciledOperation = true
			} else {
				reconciled, reconcileErr := s.runtime.Operations.ReconcileOperation(ctx, engine.ReconcileOperationRequest{OperationID: latest.ID})
				if reconcileErr != nil {
					return engine.ResumeSessionResult{}, reconcileErr
				}
				latest = &reconciled
				recovery = recoveryFromOperation(latest)
				reconciledOperation = true
			}
		case engine.OperationStateInterrupted:
			if latest.Reconciliation != nil {
				recovery = recoveryFromOperation(latest)
				reconciledOperation = true
			}
		}
	}

	if !reconciledOperation {
		recovery = s.recoverSession(ctx, request.SessionID)
	}
	if err := requestContextError(ctx); err != nil {
		return engine.ResumeSessionResult{}, err
	}
	transcript, err := s.runtime.Sessions.LoadTranscript(request.SessionID)
	if err != nil {
		return engine.ResumeSessionResult{}, mapSessionStoreError("could not load session transcript", err)
	}
	if err := s.runtime.Sessions.MarkActive(request.SessionID); err != nil {
		return engine.ResumeSessionResult{}, mapSessionStoreError("could not activate session", err)
	}
	s.setRecovery(request.SessionID, recovery)
	s.runtime.SessionID = request.SessionID
	s.runtime.HasActiveSession = true
	entries := make([]engine.TranscriptEntry, 0, len(transcript.Records))
	for _, record := range transcript.Records {
		var role engine.TranscriptRole
		switch record.Type {
		case "user":
			role = engine.TranscriptRoleUser
		case "assistant":
			role = engine.TranscriptRoleAssistant
		default:
			continue
		}
		entries = append(entries, engine.TranscriptEntry{
			Role:      role,
			Content:   record.Content,
			CreatedAt: record.CreatedAt,
		})
	}
	updatedSummary, err := s.findSession(request.SessionID)
	if err != nil {
		return engine.ResumeSessionResult{}, err
	}
	value, err := s.sessionFromSummary(ctx, updatedSummary)
	if err != nil {
		return engine.ResumeSessionResult{}, err
	}
	recovery, err = s.applyCheckpointRestoreState(value.ID, value.LastOperation, recovery)
	if err != nil {
		return engine.ResumeSessionResult{}, mapSessionStoreError("could not load checkpoint review state", err)
	}
	recovery.AvailableActions = availableRecoveryActions(value, recovery)
	s.setRecovery(value.ID, recovery)
	return engine.ResumeSessionResult{Session: value, Transcript: entries, Recovery: cloneSessionRecovery(recovery)}, nil
}

func (s *engineService) CloseSession(ctx context.Context, request engine.CloseSessionRequest) error {
	if err := s.requireReady(ctx); err != nil {
		return err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return err
	}
	if _, err := s.findSession(request.SessionID); err != nil {
		return err
	}
	active, err := s.runtime.Operations.HasActiveOperation(ctx, request.SessionID)
	if err != nil {
		return err
	}
	if active {
		return engine.NewServiceError(engine.CodeConflict, "session has an unresolved operation and cannot be closed", false, nil)
	}

	conversationID, err := s.runtime.Sessions.LoadConversationID(request.SessionID)
	if err != nil {
		return mapSessionStoreError("could not load session conversation", err)
	}
	if err := s.runtime.agentProvider.CloseSession(ctx, conversationID); err != nil {
		return engine.NewServiceError(engine.CodeUnavailable, "could not release the active conversation", true, err)
	}
	if err := s.runtime.Sessions.MarkInactive(request.SessionID); err != nil {
		return mapSessionStoreError("could not close session", err)
	}
	if s.runtime.SessionID == request.SessionID {
		s.runtime.HasActiveSession = false
	}
	return nil
}

func (s *engineService) SubmitOperation(
	ctx context.Context,
	request engine.SubmitOperationRequest,
) (engine.Operation, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	if err := validateLogicalSessionID(request.SessionID); err != nil {
		return engine.Operation{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
	}
	summary, err := s.findSession(request.SessionID)
	if err != nil {
		return engine.Operation{}, err
	}
	if existing, found, lookupErr := s.runtime.Operations.FindIdempotentOperation(ctx, request); lookupErr != nil {
		return engine.Operation{}, lookupErr
	} else if found {
		if err := s.runtime.Sessions.AppendSessionTitle(request.SessionID, existing.ID, request.Prompt); err != nil {
			return engine.Operation{}, engine.NewServiceError(engine.CodeUnavailable, "accepted session prompt could not be persisted", true, err)
		}
		return existing, nil
	}
	if !summary.Active {
		return engine.Operation{}, engine.NewServiceError(engine.CodeFailedPrecondition, "session must be resumed before submitting a prompt", false, nil)
	}
	latest, err := s.runtime.Operations.LatestOperationForSession(ctx, request.SessionID)
	if err != nil {
		return engine.Operation{}, err
	}
	recovery := s.recoveryForSession(request.SessionID, sessionOperationSnapshot(latest))
	recovery, err = s.applyCheckpointRestoreState(request.SessionID, sessionOperationSnapshot(latest), recovery)
	if err != nil {
		return engine.Operation{}, mapSessionStoreError("could not load checkpoint review state", err)
	}
	if recovery.RequiresReview {
		return engine.Operation{}, engine.NewServiceError(engine.CodeFailedPrecondition, "review the workspace and external effects after checkpoint restoration before submitting a prompt", false, nil)
	}
	if request.RetryOfOperationID != "" {
		transcript, transcriptErr := s.runtime.Sessions.LoadTranscript(request.SessionID)
		if transcriptErr != nil {
			return engine.Operation{}, mapSessionStoreError("could not load the previous prompt for retry", transcriptErr)
		}
		if retryErr := validateFailedOperationRetry(request, latest, transcript); retryErr != nil {
			return engine.Operation{}, retryErr
		}
	}
	if recovery.State != engine.RecoveryStateClean && recovery.State != engine.RecoveryStateRecovered {
		return engine.Operation{}, engine.NewServiceError(engine.CodeFailedPrecondition, "session recovery must be completed before submitting a prompt", false, nil)
	}
	operation, err := s.runtime.Operations.SubmitOperation(ctx, request)
	if err == nil {
		// Persist the display transcript before returning acceptance to the host.
		// The operation ID makes this write safe to retry if persistence fails
		// after the operation manager has already durably accepted the request.
		if persistErr := s.runtime.Sessions.AppendSessionTitle(request.SessionID, operation.ID, request.Prompt); persistErr != nil {
			return engine.Operation{}, engine.NewServiceError(engine.CodeUnavailable, "accepted session prompt could not be persisted", true, persistErr)
		}
		// A new explicit prompt acknowledges the previous recovered frontier.
		// Do not attach that prior cursor or uncertainty warning to this run.
		s.setRecovery(request.SessionID, engine.SessionRecovery{
			State:       engine.RecoveryStateClean,
			RecoveredAt: time.Now().UTC(),
		})
	}
	return operation, err
}

func validateFailedOperationRetry(
	request engine.SubmitOperationRequest,
	latest *engine.Operation,
	transcript session.Transcript,
) error {
	if latest == nil || latest.ID != request.RetryOfOperationID {
		return engine.NewServiceError(engine.CodeFailedPrecondition, "only the latest failed chat turn can be retried", false, nil)
	}
	if latest.State != engine.OperationStateFailed || latest.Failure == nil || !latest.Failure.Retryable {
		return engine.NewServiceError(engine.CodeFailedPrecondition, "this failed chat turn is not marked retryable", false, nil)
	}
	for index := len(transcript.Records) - 1; index >= 0; index-- {
		record := transcript.Records[index]
		if record.Type != "user" {
			continue
		}
		if record.Content != request.Prompt {
			return engine.NewServiceError(engine.CodeFailedPrecondition, "the retry prompt does not match the original chat turn", false, nil)
		}
		return nil
	}
	return engine.NewServiceError(engine.CodeFailedPrecondition, "the original chat prompt is not available for retry", false, nil)
}

func (s *engineService) GetOperation(ctx context.Context, request engine.GetOperationRequest) (engine.Operation, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	return s.runtime.Operations.GetOperation(ctx, request)
}

const maxSharedTerminalSelectionBytes = 128 * 1024
const maxSharedTerminalPreviewBytes = 24 * 1024

func (s *engineService) PreviewTerminalOutput(ctx context.Context, request engine.PreviewTerminalOutputRequest) (engine.PreviewTerminalOutputResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.PreviewTerminalOutputResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return engine.PreviewTerminalOutputResult{}, engine.NewServiceError(engine.CodeCancelled, "terminal output preview was cancelled", false, err)
	}
	if len(request.Text) == 0 {
		return engine.PreviewTerminalOutputResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "selected terminal output is empty", false, nil)
	}
	if len(request.Text) > maxSharedTerminalSelectionBytes {
		return engine.PreviewTerminalOutputResult{}, engine.NewServiceError(engine.CodeInvalidArgument, "selected terminal output exceeds the 128 KiB limit; select a smaller range", false, nil)
	}
	preview, originalBytes, truncated := activityevents.FormatOutputPreview(request.Text, maxSharedTerminalPreviewBytes)
	return engine.PreviewTerminalOutputResult{Preview: preview, OriginalBytes: originalBytes, Truncated: truncated}, nil
}

func (s *engineService) ListOperations(ctx context.Context, request engine.ListOperationsRequest) (engine.ListOperationsResult, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ListOperationsResult{}, err
	}
	if request.SessionID != "" {
		if err := validateLogicalSessionID(request.SessionID); err != nil {
			return engine.ListOperationsResult{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, nil)
		}
		if _, err := s.findSession(request.SessionID); err != nil {
			return engine.ListOperationsResult{}, err
		}
	}
	return s.runtime.Operations.ListOperations(ctx, engine.ListOperationsRequest{
		SessionID: request.SessionID,
		Limit:     request.Limit,
	})
}

func (s *engineService) ListPendingApprovals(ctx context.Context, request engine.ListPendingApprovalsRequest) ([]engine.Approval, error) {
	if err := s.requireReady(ctx); err != nil {
		return nil, err
	}
	return s.runtime.Operations.ListPendingApprovals(ctx, request)
}

func (s *engineService) CancelOperation(ctx context.Context, request engine.CancelOperationRequest) (engine.Operation, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	return s.runtime.Operations.CancelOperation(ctx, request)
}

func (s *engineService) ReconcileOperation(ctx context.Context, request engine.ReconcileOperationRequest) (engine.Operation, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.Operation{}, err
	}
	operation, err := s.runtime.Operations.ReconcileOperation(ctx, request)
	if err != nil {
		return engine.Operation{}, err
	}
	if operation.Reconciliation != nil {
		s.setRecovery(operation.SessionID, recoveryFromOperation(&operation))
	}
	return operation, nil
}

func (s *engineService) SubscribeOperationEvents(
	ctx context.Context,
	request engine.SubscribeOperationEventsRequest,
) (<-chan engine.Event, error) {
	if err := s.requireReady(ctx); err != nil {
		return nil, err
	}
	return s.runtime.Operations.SubscribeOperationEvents(ctx, request)
}

func (s *engineService) RespondToApproval(ctx context.Context, request engine.ApprovalResponse) error {
	if err := s.requireReady(ctx); err != nil {
		return err
	}
	return s.runtime.Operations.RespondToApproval(ctx, request)
}

var errUsageCSVByteLimit = errors.New("usage CSV byte limit exceeded")

const (
	defaultUsageReportRange  = 30 * 24 * time.Hour
	maxUsageReportRange      = 366 * 24 * time.Hour
	maxUsageReportRecords    = 10000
	maxUsageAggregateEntries = 100
	maxUsageDayEntries       = 367
	maxUsageCSVBytes         = 128 << 10
)

// boundedBuffer refuses writes that would exceed its configured size. It is
// used only for a single bounded CSV response, never for arbitrary file paths.
type boundedBuffer struct {
	bytes.Buffer
	maxBytes int
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
	if len(value) > b.maxBytes-b.Len() {
		return 0, errUsageCSVByteLimit
	}
	return b.Buffer.Write(value)
}

func (s *engineService) GetUsageReport(
	ctx context.Context,
	requested engine.UsageReportFilter,
) (engine.UsageReport, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.UsageReport{}, err
	}
	if s.runtime.CostService == nil {
		return engine.UsageReport{}, engine.NewServiceError(
			engine.CodeUnavailable,
			"usage reporting is unavailable because usage storage could not be opened",
			true,
			nil,
		)
	}
	filter, normalized, err := normalizeUsageReportFilter(requested)
	if err != nil {
		return engine.UsageReport{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, err)
	}
	filter.Limit = maxUsageReportRecords + 1

	report, err := s.runtime.CostService.Report(ctx, filter)
	if err != nil {
		if ctxErr := requestContextError(ctx); ctxErr != nil {
			return engine.UsageReport{}, ctxErr
		}
		return engine.UsageReport{}, engine.NewServiceError(
			engine.CodeUnavailable,
			"could not read usage records; usage storage may be unavailable",
			true,
			err,
		)
	}
	if report.Requests > maxUsageReportRecords {
		return engine.UsageReport{}, engine.NewServiceError(
			engine.CodeFailedPrecondition,
			fmt.Sprintf("usage report exceeds the %d-record limit; narrow the date range or filters", maxUsageReportRecords),
			false,
			nil,
		)
	}

	byProvider, providerTruncated := mapUsageAggregates(report.ByProvider, maxUsageAggregateEntries)
	byModel, modelTruncated := mapUsageAggregates(report.ByModel, maxUsageAggregateEntries)
	bySession, sessionTruncated := mapUsageAggregates(report.BySession, maxUsageAggregateEntries)
	byTask, taskTruncated := mapUsageAggregates(report.ByTask, maxUsageAggregateEntries)
	byDay, dayTruncated := mapUsageAggregates(report.ByDay, maxUsageDayEntries)

	return engine.UsageReport{
		Filter:                    normalized,
		Requests:                  report.Requests,
		SucceededRequests:         report.SucceededRequests,
		FailedRequests:            report.FailedRequests,
		InputTokens:               report.InputTokens,
		OutputTokens:              report.OutputTokens,
		CachedInputTokens:         report.CachedInputTokens,
		CacheWriteInputTokens:     report.CacheWriteInputTokens,
		CacheReadRequests:         report.CacheReadRequests,
		CacheWriteRequests:        report.CacheWriteRequests,
		CacheHitRate:              report.CacheHitRate,
		NoCacheInputCostUSD:       report.NoCacheInputCostUSD,
		ActualInputCostUSD:        report.ActualInputCostUSD,
		CacheSavingsUSD:           report.CacheSavingsUSD,
		CacheSavingsKnownRequests: report.CacheSavingsKnownRequests,
		ReasoningTokens:           report.ReasoningTokens,
		TotalTokens:               report.TotalTokens,
		EstimatedSpendUSD:         report.EstimatedSpendUSD,
		UnknownPricingRequests:    report.UnknownPricingRequests,
		UnavailableUsageRequests:  report.UnavailableUsageRequests,
		NoChargeRequests:          report.NoChargeRequests,
		TrackedTasks:              report.TrackedTasks,
		AverageCostTasks:          report.AverageCostTasks,
		AverageTaskCostUSD:        report.AverageTaskCostUSD,
		ByProvider:                byProvider,
		ByModel:                   byModel,
		BySession:                 bySession,
		ByTask:                    byTask,
		ByDay:                     byDay,
		ByProviderTruncated:       providerTruncated,
		ByModelTruncated:          modelTruncated,
		BySessionTruncated:        sessionTruncated,
		ByTaskTruncated:           taskTruncated,
		ByDayTruncated:            dayTruncated,
	}, nil
}

func (s *engineService) ExportUsageCSV(
	ctx context.Context,
	requested engine.UsageReportFilter,
) (engine.UsageCSVExport, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.UsageCSVExport{}, err
	}
	if s.runtime.CostService == nil {
		return engine.UsageCSVExport{}, engine.NewServiceError(
			engine.CodeUnavailable,
			"usage export is unavailable because usage storage could not be opened",
			true,
			nil,
		)
	}
	filter, _, err := normalizeUsageReportFilter(requested)
	if err != nil {
		return engine.UsageCSVExport{}, engine.NewServiceError(engine.CodeInvalidArgument, err.Error(), false, err)
	}

	output := &boundedBuffer{maxBytes: maxUsageCSVBytes}
	recordCount, err := s.runtime.CostService.ExportCSVWithLimit(ctx, filter, output, maxUsageReportRecords)
	if err != nil {
		if ctxErr := requestContextError(ctx); ctxErr != nil {
			return engine.UsageCSVExport{}, ctxErr
		}
		if errors.Is(err, cost.ErrExportRecordLimitExceeded) || errors.Is(err, errUsageCSVByteLimit) {
			return engine.UsageCSVExport{}, engine.NewServiceError(
				engine.CodeFailedPrecondition,
				fmt.Sprintf("usage CSV exceeds the configured export limit of %d records or %d bytes; narrow the date range or filters", maxUsageReportRecords, maxUsageCSVBytes),
				false,
				err,
			)
		}
		return engine.UsageCSVExport{}, engine.NewServiceError(
			engine.CodeUnavailable,
			"could not export usage records; usage storage may be unavailable",
			true,
			err,
		)
	}

	generatedAt := time.Now().UTC()
	return engine.UsageCSVExport{
		Filename:    "coder-usage-" + generatedAt.Format("20060102-150405") + ".csv",
		ContentType: "text/csv; charset=utf-8",
		Content:     output.String(),
		RecordCount: recordCount,
		SizeBytes:   output.Len(),
		GeneratedAt: generatedAt,
	}, nil
}

func normalizeUsageReportFilter(requested engine.UsageReportFilter) (usage.Filter, engine.UsageReportFilter, error) {
	now := time.Now().UTC()
	normalized := requested
	if requested.From.IsZero() && requested.Until.IsZero() {
		normalized.Until = now
		normalized.From = now.Add(-defaultUsageReportRange)
	} else if requested.From.IsZero() || requested.Until.IsZero() {
		return usage.Filter{}, engine.UsageReportFilter{}, fmt.Errorf("both from and until are required when specifying a date range")
	}
	normalized.From = normalized.From.UTC()
	normalized.Until = normalized.Until.UTC()
	if !normalized.From.Before(normalized.Until) {
		return usage.Filter{}, engine.UsageReportFilter{}, fmt.Errorf("from must be earlier than until; until is exclusive")
	}
	if normalized.Until.Sub(normalized.From) > maxUsageReportRange {
		return usage.Filter{}, engine.UsageReportFilter{}, fmt.Errorf("usage date ranges cannot exceed %d days", int(maxUsageReportRange/(24*time.Hour)))
	}
	if normalized.From.After(now.Add(time.Minute)) {
		return usage.Filter{}, engine.UsageReportFilter{}, fmt.Errorf("usage date range cannot start in the future")
	}

	normalized.Provider = strings.TrimSpace(normalized.Provider)
	normalized.Model = strings.TrimSpace(normalized.Model)
	normalized.SessionID = strings.TrimSpace(normalized.SessionID)
	normalized.TaskID = strings.TrimSpace(normalized.TaskID)
	if err := validateUsageFilterValue("provider", normalized.Provider, 128); err != nil {
		return usage.Filter{}, engine.UsageReportFilter{}, err
	}
	if err := validateUsageFilterValue("model", normalized.Model, 256); err != nil {
		return usage.Filter{}, engine.UsageReportFilter{}, err
	}
	if err := validateUsageFilterValue("task ID", normalized.TaskID, 256); err != nil {
		return usage.Filter{}, engine.UsageReportFilter{}, err
	}
	if normalized.SessionID != "" {
		if err := validateLogicalSessionID(normalized.SessionID); err != nil {
			return usage.Filter{}, engine.UsageReportFilter{}, fmt.Errorf("session_id is invalid")
		}
	}
	return usage.Filter{
		From: normalized.From, Until: normalized.Until,
		Provider: normalized.Provider, Model: normalized.Model,
		SessionID: normalized.SessionID, TaskID: normalized.TaskID,
	}, normalized, nil
}

func validateUsageFilterValue(name, value string, maxBytes int) error {
	if len(value) > maxBytes || strings.IndexFunc(value, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return fmt.Errorf("%s filter must be no longer than %d bytes and contain no control characters", name, maxBytes)
	}
	return nil
}

func truncateUsageLabel(value string, maximum int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, value)
	if len(value) <= maximum {
		return value
	}
	end := maximum - 3
	for end > 0 && !utf8.RuneStart(value[end]) {
		end--
	}
	return value[:end] + "..."
}

func mapUsageAggregates(values []cost.Aggregate, maximum int) ([]engine.UsageAggregate, bool) {
	limit := min(len(values), maximum)
	result := make([]engine.UsageAggregate, 0, limit)
	for _, value := range values[:limit] {
		result = append(result, engine.UsageAggregate{
			Key:                      truncateUsageLabel(value.Key, 128),
			Provider:                 truncateUsageLabel(value.Provider, 64),
			Model:                    truncateUsageLabel(value.Model, 128),
			Requests:                 value.Requests,
			KnownCostRequests:        value.KnownCostRequests,
			InputTokens:              value.InputTokens,
			OutputTokens:             value.OutputTokens,
			CachedInputTokens:        value.CachedInputTokens,
			CacheWriteInputTokens:    value.CacheWriteInputTokens,
			CacheReadRequests:        value.CacheReadRequests,
			CacheWriteRequests:       value.CacheWriteRequests,
			NoCacheInputCostUSD:      value.NoCacheInputCostUSD,
			ActualInputCostUSD:       value.ActualInputCostUSD,
			CacheSavingsUSD:          value.CacheSavingsUSD,
			ReasoningTokens:          value.ReasoningTokens,
			TotalTokens:              value.TotalTokens,
			EstimatedSpendUSD:        value.EstimatedSpendUSD,
			UnknownPricingRequests:   value.UnknownPricingRequests,
			UnavailableUsageRequests: value.UnavailableUsageRequests,
			NoChargeRequests:         value.NoChargeRequests,
		})
	}
	return result, len(values) > limit
}

// GetModelSnapshot reports the current model and safe provider discovery
// results. The current configuration is copied under the session lock; network
// discovery then runs without blocking prompt submission.
func (s *engineService) GetModelSnapshot(ctx context.Context) (engine.ModelSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ModelSnapshot{}, err
	}

	s.sessionMu.Lock()
	cfg := s.runtime.Config
	s.sessionMu.Unlock()

	return s.modelSnapshotWithDiscovery(ctx, cfg), nil
}

// SelectModel validates and preflights a provider/model before atomically
// persisting the non-secret configuration and activating the replacement agent.
// sessionMu serializes this transition with session changes and prompt submit.
func (s *engineService) SelectModel(
	ctx context.Context,
	request engine.SelectModelRequest,
) (engine.ModelSnapshot, error) {
	if err := s.requireReady(ctx); err != nil {
		return engine.ModelSnapshot{}, err
	}

	provider := strings.ToLower(strings.TrimSpace(request.Provider))
	modelID := strings.TrimSpace(request.Model)
	if !supportedModelProvider(provider) {
		return engine.ModelSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "unsupported model provider", false, nil)
	}
	if modelID == "" || len(modelID) > 256 || strings.IndexFunc(modelID, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return engine.ModelSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "model ID must be a non-empty value no longer than 256 bytes", false, nil)
	}

	baseURL := strings.TrimSpace(request.BaseURL)
	if baseURL == "" {
		baseURL = model.DefaultBaseURL(provider)
	}
	normalizedURL, err := validateModelBaseURL(baseURL)
	if err != nil {
		return engine.ModelSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "model base URL must be an absolute HTTP or HTTPS URL without embedded credentials, query parameters, or fragments", false, err)
	}

	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if err := s.requireReady(ctx); err != nil {
		return engine.ModelSnapshot{}, err
	}

	if s.runtime.Operations.ActiveOperationCount() > 0 || s.runtime.Approval.PendingTotal() > 0 {
		return engine.ModelSnapshot{}, engine.NewServiceError(
			engine.CodeConflict,
			"provider/model cannot be changed while an operation or approval is unresolved",
			false,
			nil,
		)
	}
	activeSessionID := ""
	if s.runtime.SessionID != "" {
		summary, err := s.findSession(s.runtime.SessionID)
		if err != nil {
			return engine.ModelSnapshot{}, err
		}
		if summary.Active {
			activeSessionID = summary.ID
			latest, err := s.runtime.Operations.LatestOperationForSession(ctx, activeSessionID)
			if err != nil {
				return engine.ModelSnapshot{}, err
			}
			recovery := s.recoveryForSession(activeSessionID, sessionOperationSnapshot(latest))
			if recovery.State != engine.RecoveryStateClean && recovery.State != engine.RecoveryStateRecovered {
				return engine.ModelSnapshot{}, engine.NewServiceError(
					engine.CodeFailedPrecondition,
					"session recovery must be completed before changing provider/model",
					false,
					nil,
				)
			}
		}
	}

	previous := s.runtime.Config
	next := previous
	next.Model.Provider = provider
	next.Model.BaseURL = normalizedURL
	next.Model.Model = modelID

	previousBaseURL := strings.TrimRight(strings.TrimSpace(previous.Model.BaseURL), "/")
	if previousBaseURL == "" {
		previousBaseURL = model.DefaultBaseURL(previous.Model.Provider)
	}
	if previous.Model.Provider != provider || previousBaseURL != normalizedURL {
		// A key or environment-variable reference configured for another
		// provider/endpoint must never be forwarded to the new endpoint.
		next.Model.APIKey = ""
		next.Model.APIKeyEnv = ""
		next.Model.NoCharge = false
	}
	if err := next.Validate(); err != nil {
		return engine.ModelSnapshot{}, engine.NewServiceError(engine.CodeInvalidArgument, "selected model configuration is invalid", false, err)
	}
	if err := model.Preflight(ctx, next.Model); err != nil {
		return engine.ModelSnapshot{}, mapModelPreflightError(err)
	}

	prepared, err := s.runtime.buildAgent(next)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "api key is missing") {
			return engine.ModelSnapshot{}, engine.NewServiceError(
				engine.CodeFailedPrecondition,
				"provider credentials are missing; configure the required environment-variable reference",
				false,
				err,
			)
		}
		return engine.ModelSnapshot{}, engine.NewServiceError(
			engine.CodeFailedPrecondition,
			"the selected provider/model could not be initialized; check its configuration and availability",
			false,
			err,
		)
	}

	if err := config.Save(s.runtime.ConfigPath, next); err != nil {
		return engine.ModelSnapshot{}, engine.NewServiceError(
			engine.CodeUnavailable,
			"could not persist the selected model configuration",
			true,
			err,
		)
	}
	if activeSessionID != "" {
		sessionModel := provider + "/" + modelID
		if err := s.runtime.Sessions.SetModel(activeSessionID, sessionModel); err != nil {
			rollbackErr := config.Save(s.runtime.ConfigPath, previous)
			if rollbackErr != nil {
				return engine.ModelSnapshot{}, engine.NewServiceError(
					engine.CodeInternal,
					"model selection could not be completed and configuration rollback failed",
					false,
					fmt.Errorf("session metadata update: %v; config rollback: %w", err, rollbackErr),
				)
			}
			return engine.ModelSnapshot{}, engine.NewServiceError(
				engine.CodeUnavailable,
				"could not update the active session's model metadata",
				true,
				err,
			)
		}
	}

	s.runtime.Config = next
	s.runtime.Engine = prepared
	if s.runtime.agentProvider != nil {
		s.runtime.agentProvider.Set(prepared)
	}
	return s.modelSnapshotWithDiscovery(ctx, next), nil
}

func (s *engineService) modelSnapshotWithDiscovery(ctx context.Context, cfg config.Config) engine.ModelSnapshot {
	discovered := model.DiscoverProviderModels(ctx, cfg.Model, 2*time.Second)
	providers := make([]engine.ProviderModelOption, 0, len(discovered))
	for _, item := range discovered {
		providers = append(providers, engine.ProviderModelOption{
			Provider:           item.Provider,
			Label:              item.Label,
			BaseURL:            item.BaseURL,
			DiscoverySupported: item.DiscoverySupported,
			Status:             engine.ProviderModelStatus(item.Status),
			Models:             append([]string(nil), item.Models...),
			Message:            item.Message,
		})
	}
	return engine.ModelSnapshot{
		Provider:          cfg.Model.Provider,
		Model:             cfg.Model.Model,
		BaseURL:           model.SafeBaseURL(cfg.Model.BaseURL),
		CredentialPresent: model.HasConfiguredCredential(cfg.Model),
		Providers:         providers,
	}
}

func supportedModelProvider(provider string) bool {
	switch provider {
	case "lm_studio", "ollama", "openai", "openai_compatible":
		return true
	default:
		return false
	}
}

func validateModelBaseURL(value string) (string, error) {
	if value == "" || len(value) > 2048 {
		return "", fmt.Errorf("base URL must contain 1 to 2048 bytes")
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", err
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" ||
		parsed.Fragment != "" {
		return "", fmt.Errorf("base URL is outside the supported endpoint format")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func mapModelPreflightError(err error) error {
	var preflight *model.PreflightError
	if !errors.As(err, &preflight) || preflight == nil {
		return engine.NewServiceError(engine.CodeFailedPrecondition, "the selected model failed provider preflight", false, err)
	}
	switch preflight.Kind {
	case "invalid_model":
		return engine.NewServiceError(engine.CodeInvalidArgument, preflight.Message, false, err)
	case "credentials_required", "credentials_invalid":
		return engine.NewServiceError(engine.CodeFailedPrecondition, preflight.Message, false, err)
	case "model_not_found":
		return engine.NewServiceError(engine.CodeNotFound, preflight.Message, false, err)
	case "unavailable":
		return engine.NewServiceError(engine.CodeUnavailable, preflight.Message, true, err)
	default:
		return engine.NewServiceError(engine.CodeFailedPrecondition, preflight.Message, false, err)
	}
}

// Close starts process resource cleanup once and lets the caller bound its wait
// independently. A timed-out caller does not abandon the cleanup goroutine.
func (s *engineService) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.state = engine.ServiceStateStopping
		s.mu.Unlock()
		go func() {
			s.sessionMu.Lock()
			if s.runtime != nil {
				s.runtime.Close(nil)
			}
			s.sessionMu.Unlock()
			s.mu.Lock()
			s.state = engine.ServiceStateStopped
			s.mu.Unlock()
			close(s.closeDone)
		}()
	})
	select {
	case <-s.closeDone:
		return s.closeErr
	case <-ctx.Done():
		return requestContextError(ctx)
	}
}

func (s *engineService) requireReady(ctx context.Context) error {
	if err := requestContextError(ctx); err != nil {
		return err
	}
	s.mu.RLock()
	state := s.state
	s.mu.RUnlock()
	if state != engine.ServiceStateReady {
		return engine.NewServiceError(engine.CodeUnavailable, "engine service is not ready", true, nil)
	}
	if s.runtime == nil || s.runtime.Sessions == nil || s.runtime.Operations == nil {
		return engine.NewServiceError(engine.CodeUnavailable, "engine runtime is unavailable", true, nil)
	}
	return nil
}

func (s *engineService) sessionFromSummary(ctx context.Context, summary session.Summary) (engine.Session, error) {
	if err := validateLogicalSessionID(summary.ID); err != nil {
		return engine.Session{}, engine.NewServiceError(engine.CodeInternal, "stored session has an invalid identifier", false, err)
	}
	value := engine.Session{
		ID:        summary.ID,
		Title:     activityevents.FormatText(summary.Title),
		Workspace: summary.Workspace,
		Model:     summary.Model,
		State:     engine.SessionStateInactive,
		CreatedAt: summary.CreatedAt,
	}
	if summary.Active {
		value.State = engine.SessionStateActive
	}
	latest, err := s.runtime.Operations.LatestOperationForSession(ctx, summary.ID)
	if err != nil {
		return engine.Session{}, err
	}
	// Keep the latest operation ID visible to hosts so checkpoint restores can
	// include a stale-view guard. Renderers must not attach this operation's
	// timeline to a restored transcript while RestoredCheckpointID is set.
	value.LastOperation = sessionOperationSnapshot(latest)
	return value, nil
}

func (s *engineService) findSession(sessionID string) (session.Summary, error) {
	summaries, err := s.runtime.Sessions.List()
	if err != nil {
		return session.Summary{}, engine.NewServiceError(engine.CodeUnavailable, "could not read workspace sessions", true, err)
	}
	for _, summary := range summaries {
		if summary.ID == sessionID {
			return summary, nil
		}
	}
	return session.Summary{}, engine.NewServiceError(engine.CodeNotFound, "session was not found", false, os.ErrNotExist)
}

func (s *engineService) recoverSession(ctx context.Context, sessionID string) engine.SessionRecovery {
	ctx = session.WithID(ctx, sessionID)
	conversationID, history, err := conversationForSession(s.runtime.Sessions, sessionID)
	if err != nil {
		return engine.SessionRecovery{
			State:       engine.RecoveryStateNeedsAttention,
			Warnings:    []string{"The session checkpoint could not be loaded; inspect the session before continuing."},
			RecoveredAt: time.Now().UTC(),
		}
	}
	details, uncertainTools, err := s.runtime.agentProvider.RecoverSessionDetails(ctx, conversationID, history)
	frontier := recoveryFrontierFromAgentDetails(details)
	if err != nil {
		if ctx.Err() != nil {
			return engine.SessionRecovery{
				State:    engine.RecoveryStateNeedsAttention,
				Warnings: []string{"Session recovery was interrupted."},
				Frontier: frontier,
			}
		}
		return engine.SessionRecovery{
			State:       engine.RecoveryStateNeedsAttention,
			Warnings:    []string{"The previous execution checkpoint could not be reconciled; inspect the session before continuing."},
			RecoveredAt: time.Now().UTC(),
			Frontier:    frontier,
		}
	}
	if len(uncertainTools) > 0 {
		return engine.SessionRecovery{
			State:              engine.RecoveryStateRecovered,
			UncertainToolNames: append([]string(nil), uncertainTools...),
			Warnings:           []string{"Indeterminate tool outcomes were recorded as unknown; inspect their side effects before assuming success or failure."},
			RecoveredAt:        time.Now().UTC(),
			Frontier:           frontier,
		}
	}
	return engine.SessionRecovery{State: engine.RecoveryStateClean, RecoveredAt: time.Now().UTC(), Frontier: frontier}
}

func (s *engineService) recoveryForSession(sessionID string, lastOperation *engine.SessionOperationSnapshot) engine.SessionRecovery {
	s.mu.RLock()
	cached, ok := s.recoveryBySession[sessionID]
	s.mu.RUnlock()
	if ok {
		return cloneSessionRecovery(cached)
	}
	if lastOperation != nil && lastOperation.Reconciliation != nil {
		return recoveryFromOperationSnapshot(lastOperation)
	}
	return engine.SessionRecovery{State: engine.RecoveryStateUnknown}
}

func (s *engineService) applyCheckpointRestoreState(
	sessionID string,
	lastOperation *engine.SessionOperationSnapshot,
	recovery engine.SessionRecovery,
) (engine.SessionRecovery, error) {
	state, err := s.runtime.Sessions.CheckpointRestoreState(sessionID)
	if err != nil {
		return engine.SessionRecovery{}, err
	}
	if state.CheckpointID == "" {
		return recovery, nil
	}
	// A restore marker is not sufficient by itself: verify that the immutable
	// payload still exists and belongs to this session before exposing a
	// review/continue action after restart.
	if _, err := s.runtime.Sessions.LoadCheckpoint(sessionID, state.CheckpointID); err != nil {
		return engine.SessionRecovery{}, fmt.Errorf("load restored conversation checkpoint: %w", err)
	}
	latestOperationID := ""
	if lastOperation != nil {
		latestOperationID = lastOperation.ID
	}
	if state.OperationID != latestOperationID {
		return recovery, nil
	}

	recovery.State = engine.RecoveryStateRecovered
	recovery.RequiresReview = !state.Reviewed
	recovery.RestoredCheckpointID = state.CheckpointID
	recovery.Warnings = appendUniqueRecoveryWarning(
		recovery.Warnings,
		"The conversation is restored from a saved checkpoint. Workspace files, Git changes and external side effects were not rolled back.",
	)
	if recovery.RequiresReview {
		recovery.AvailableActions = []engine.RecoveryAction{engine.RecoveryActionInspectOnly}
	} else {
		recovery.AvailableActions = []engine.RecoveryAction{
			engine.RecoveryActionContinueSession,
			engine.RecoveryActionInspectOnly,
		}
	}
	return recovery, nil
}

func (s *engineService) setRecovery(sessionID string, recovery engine.SessionRecovery) {
	s.mu.Lock()
	s.recoveryBySession[sessionID] = cloneSessionRecovery(recovery)
	s.mu.Unlock()
}

func sessionOperationSnapshot(operation *engine.Operation) *engine.SessionOperationSnapshot {
	if operation == nil {
		return nil
	}
	snapshot := &engine.SessionOperationSnapshot{
		EventCursor: operation.EventCursor,
		ID:          operation.ID,
		State:       operation.State,
		SubmittedAt: operation.SubmittedAt,
		StartedAt:   operation.StartedAt,
		UpdatedAt:   operation.UpdatedAt,
		FinishedAt:  operation.FinishedAt,
	}
	if operation.Reconciliation != nil {
		snapshot.Reconciliation = &engine.OperationReconciliationSnapshot{
			State:              operation.Reconciliation.State,
			UncertainToolNames: append([]string(nil), operation.Reconciliation.UncertainToolNames...),
			Warnings:           append([]string(nil), operation.Reconciliation.Warnings...),
			ReconciledAt:       operation.Reconciliation.ReconciledAt,
			Frontier:           cloneRuntimeRecoveryFrontier(operation.Reconciliation.Frontier),
		}
	}
	return snapshot
}

func recoveryFromOperation(operation *engine.Operation) engine.SessionRecovery {
	if operation == nil {
		return engine.SessionRecovery{State: engine.RecoveryStateUnknown}
	}
	return recoveryFromOperationSnapshot(sessionOperationSnapshot(operation))
}

func recoveryFromOperationSnapshot(operation *engine.SessionOperationSnapshot) engine.SessionRecovery {
	if operation == nil || operation.Reconciliation == nil {
		return engine.SessionRecovery{State: engine.RecoveryStateUnknown}
	}
	return engine.SessionRecovery{
		State:              operation.Reconciliation.State,
		UncertainToolNames: append([]string(nil), operation.Reconciliation.UncertainToolNames...),
		Warnings:           append([]string(nil), operation.Reconciliation.Warnings...),
		RecoveredAt:        operation.Reconciliation.ReconciledAt,
		Frontier:           cloneRuntimeRecoveryFrontier(operation.Reconciliation.Frontier),
	}
}

func cloneSessionRecovery(recovery engine.SessionRecovery) engine.SessionRecovery {
	recovery.UncertainToolNames = append([]string(nil), recovery.UncertainToolNames...)
	recovery.Warnings = append([]string(nil), recovery.Warnings...)
	recovery.AvailableActions = append([]engine.RecoveryAction(nil), recovery.AvailableActions...)
	recovery.Frontier = cloneRuntimeRecoveryFrontier(recovery.Frontier)
	return recovery
}

func cloneRuntimeRecoveryFrontier(frontier *engine.RecoveryFrontier) *engine.RecoveryFrontier {
	if frontier == nil {
		return nil
	}
	copy := *frontier
	return &copy
}

func availableRecoveryActions(value engine.Session, recovery engine.SessionRecovery) []engine.RecoveryAction {
	if recovery.RequiresReview {
		return []engine.RecoveryAction{engine.RecoveryActionInspectOnly}
	}
	if recovery.RestoredCheckpointID != "" && recovery.State == engine.RecoveryStateRecovered {
		return []engine.RecoveryAction{
			engine.RecoveryActionContinueSession,
			engine.RecoveryActionInspectOnly,
		}
	}
	inactive := value.State == engine.SessionStateInactive
	if operation := value.LastOperation; operation != nil {
		switch operation.State {
		case engine.OperationStateQueued, engine.OperationStateRunning,
			engine.OperationStateAwaitingApproval, engine.OperationStateCancelling:
			return []engine.RecoveryAction{engine.RecoveryActionWaitForOperation}
		case engine.OperationStateNeedsReconciliation:
			if recovery.State == engine.RecoveryStateNeedsAttention {
				if inactive {
					return []engine.RecoveryAction{engine.RecoveryActionResumeSession, engine.RecoveryActionInspectOnly}
				}
				return []engine.RecoveryAction{engine.RecoveryActionInspectOnly}
			}
			if inactive {
				return []engine.RecoveryAction{engine.RecoveryActionResumeSession}
			}
			return []engine.RecoveryAction{engine.RecoveryActionReconcileOperation}
		}
	}
	if recovery.State == engine.RecoveryStateNeedsAttention {
		if inactive {
			return []engine.RecoveryAction{engine.RecoveryActionResumeSession, engine.RecoveryActionInspectOnly}
		}
		return []engine.RecoveryAction{engine.RecoveryActionInspectOnly}
	}
	if inactive || recovery.State == engine.RecoveryStateUnknown {
		return []engine.RecoveryAction{engine.RecoveryActionResumeSession}
	}
	if recovery.State == engine.RecoveryStateRecovered {
		return []engine.RecoveryAction{engine.RecoveryActionContinueSession, engine.RecoveryActionInspectOnly}
	}
	if recovery.State == engine.RecoveryStateClean {
		return []engine.RecoveryAction{engine.RecoveryActionContinueSession}
	}
	return []engine.RecoveryAction{engine.RecoveryActionInspectOnly}
}

func validateLogicalSessionID(id string) error {
	if len(id) != 24 {
		return errors.New("session ID must contain exactly 24 hexadecimal characters")
	}
	if _, err := hex.DecodeString(id); err != nil {
		return errors.New("session ID must contain exactly 24 hexadecimal characters")
	}
	return nil
}

func requestContextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return engine.NewServiceError(engine.CodeDeadlineExceeded, "request deadline exceeded", true, err)
		}
		return engine.NewServiceError(engine.CodeCancelled, "request was cancelled", false, err)
	}
	return nil
}

func mapSessionStoreError(message string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return engine.NewServiceError(engine.CodeNotFound, "session was not found", false, err)
	}
	return engine.NewServiceError(engine.CodeUnavailable, fmt.Sprintf("%s", message), true, err)
}
