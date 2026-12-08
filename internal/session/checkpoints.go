package session

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const maxCheckpointSnapshotBytes = 16 << 20

// CheckpointSummary is the bounded, UI-safe metadata for a saved conversation
// context. It deliberately contains no prompt, response, tool arguments or
// Agentic protocol messages.
type CheckpointSummary struct {
	ID                 string    `json:"id"`
	SessionID          string    `json:"session_id"`
	OperationID        string    `json:"operation_id"`
	CreatedAt          time.Time `json:"created_at"`
	JournalCursor      uint64    `json:"journal_cursor"`
	MessageCount       int       `json:"message_count"`
	TranscriptMessages int       `json:"transcript_messages"`
}

// CheckpointSnapshot is returned only to the trusted engine implementation.
// History is the serialized, protocol-valid Agentic context; it must never be
// included in a sidecar response.
type CheckpointSnapshot struct {
	Summary    CheckpointSummary
	History    []byte
	Transcript Transcript
}

type checkpointFile struct {
	Summary    CheckpointSummary `json:"summary"`
	History    json.RawMessage   `json:"history"`
	Transcript Transcript        `json:"transcript"`
}

func (s *Store) checkpointPath(sessionID, checkpointID string) (string, error) {
	if !validID(sessionID) || !validID(checkpointID) {
		return "", fmt.Errorf("invalid session or checkpoint ID")
	}
	return filepath.Join(s.dir, "checkpoints", sessionID, checkpointID+".json"), nil
}

// SaveCheckpoint persists a complete Agentic history together with the
// matching user-visible transcript. The snapshot file is written and synced
// before its metadata record is appended to the session journal. A checkpoint
// is immutable after creation.
func (s *Store) SaveCheckpoint(
	sessionID string,
	operationID string,
	history []byte,
	journalCursor uint64,
	messageCount int,
) (CheckpointSummary, error) {
	if !validID(sessionID) {
		return CheckpointSummary{}, fmt.Errorf("invalid session ID")
	}
	operationID = strings.TrimSpace(operationID)
	if operationID == "" || len(operationID) > 128 || strings.IndexFunc(operationID, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return CheckpointSummary{}, fmt.Errorf("operation ID must be a non-empty safe identifier")
	}
	if len(history) == 0 || len(history) > maxCheckpointSnapshotBytes || !json.Valid(history) {
		return CheckpointSummary{}, fmt.Errorf("checkpoint history must be valid JSON no larger than %d bytes", maxCheckpointSnapshotBytes)
	}
	if messageCount < 0 {
		return CheckpointSummary{}, fmt.Errorf("checkpoint message count cannot be negative")
	}

	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()

	transcript, err := s.LoadTranscript(sessionID)
	if err != nil {
		return CheckpointSummary{}, fmt.Errorf("load checkpoint transcript: %w", err)
	}
	for _, record := range transcript.Records {
		if record.Type != "user" && record.Type != "assistant" {
			return CheckpointSummary{}, fmt.Errorf("checkpoint transcript contains an unsupported record type")
		}
	}

	checkpointID, err := newID()
	if err != nil {
		return CheckpointSummary{}, fmt.Errorf("create checkpoint ID: %w", err)
	}
	summary := CheckpointSummary{
		ID:                 checkpointID,
		SessionID:          sessionID,
		OperationID:        operationID,
		CreatedAt:          time.Now().UTC(),
		JournalCursor:      journalCursor,
		MessageCount:       messageCount,
		TranscriptMessages: len(transcript.Records),
	}
	payload, err := json.Marshal(checkpointFile{
		Summary:    summary,
		History:    append(json.RawMessage(nil), history...),
		Transcript: transcript,
	})
	if err != nil {
		return CheckpointSummary{}, fmt.Errorf("encode checkpoint: %w", err)
	}
	if len(payload) > maxCheckpointSnapshotBytes {
		return CheckpointSummary{}, fmt.Errorf("checkpoint snapshot exceeds the %d byte limit", maxCheckpointSnapshotBytes)
	}

	path, err := s.checkpointPath(sessionID, checkpointID)
	if err != nil {
		return CheckpointSummary{}, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return CheckpointSummary{}, fmt.Errorf("create checkpoint directory: %w", err)
	}

	temp, err := os.CreateTemp(dir, ".checkpoint-*")
	if err != nil {
		return CheckpointSummary{}, fmt.Errorf("create checkpoint snapshot: %w", err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return CheckpointSummary{}, fmt.Errorf("secure checkpoint snapshot: %w", err)
	}
	if _, err := temp.Write(payload); err != nil {
		_ = temp.Close()
		return CheckpointSummary{}, fmt.Errorf("write checkpoint snapshot: %w", err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return CheckpointSummary{}, fmt.Errorf("sync checkpoint snapshot: %w", err)
	}
	if err := temp.Close(); err != nil {
		return CheckpointSummary{}, fmt.Errorf("close checkpoint snapshot: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return CheckpointSummary{}, fmt.Errorf("publish checkpoint snapshot: %w", err)
	}
	if dirFile, openErr := os.Open(dir); openErr == nil {
		_ = dirFile.Sync()
		_ = dirFile.Close()
	}

	if err := s.Append(sessionID, Record{
		Type:       "session_checkpoint",
		Checkpoint: &summary,
	}); err != nil {
		_ = os.Remove(path)
		return CheckpointSummary{}, fmt.Errorf("append checkpoint metadata: %w", err)
	}
	return summary, nil
}

// ListCheckpoints returns the immutable checkpoints recorded for a session,
// newest first. Missing or non-regular snapshot files are treated as corruption
// rather than silently presented as selectable.
func (s *Store) ListCheckpoints(sessionID string) ([]CheckpointSummary, error) {
	if !validID(sessionID) {
		return nil, fmt.Errorf("invalid session ID")
	}
	path := filepath.Join(s.dir, sessionID+".jsonl")
	s.mu.Lock()
	file, err := os.Open(path)
	if err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("open session journal: %w", err)
	}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var summaries []CheckpointSummary
	seen := make(map[string]struct{})
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			_ = file.Close()
			s.mu.Unlock()
			return nil, fmt.Errorf("decode session checkpoint metadata: %w", err)
		}
		if record.Type != "session_checkpoint" || record.Checkpoint == nil {
			continue
		}
		summary := *record.Checkpoint
		if summary.SessionID != sessionID || !validID(summary.ID) ||
			strings.TrimSpace(summary.OperationID) == "" || summary.CreatedAt.IsZero() {
			_ = file.Close()
			s.mu.Unlock()
			return nil, fmt.Errorf("session journal contains invalid checkpoint metadata")
		}
		if _, duplicate := seen[summary.ID]; duplicate {
			_ = file.Close()
			s.mu.Unlock()
			return nil, fmt.Errorf("session journal contains duplicate checkpoint metadata")
		}
		seen[summary.ID] = struct{}{}
		summaries = append(summaries, summary)
	}
	scanErr := scanner.Err()
	closeErr := file.Close()
	s.mu.Unlock()
	if scanErr != nil {
		return nil, fmt.Errorf("read session checkpoint metadata: %w", scanErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close session journal: %w", closeErr)
	}

	for _, summary := range summaries {
		checkpointPath, _ := s.checkpointPath(sessionID, summary.ID)
		info, err := os.Lstat(checkpointPath)
		if err != nil {
			return nil, fmt.Errorf("checkpoint %s is unavailable: %w", summary.ID, err)
		}
		if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCheckpointSnapshotBytes {
			return nil, fmt.Errorf("checkpoint %s is not a valid regular snapshot file", summary.ID)
		}
	}
	sort.Slice(summaries, func(i, j int) bool {
		if summaries[i].CreatedAt.Equal(summaries[j].CreatedAt) {
			return summaries[i].ID > summaries[j].ID
		}
		return summaries[i].CreatedAt.After(summaries[j].CreatedAt)
	})
	return summaries, nil
}

// LoadCheckpoint returns one verified immutable snapshot belonging to the
// selected logical session.
func (s *Store) LoadCheckpoint(sessionID, checkpointID string) (CheckpointSnapshot, error) {
	if !validID(sessionID) || !validID(checkpointID) {
		return CheckpointSnapshot{}, fmt.Errorf("invalid session or checkpoint ID")
	}
	summaries, err := s.ListCheckpoints(sessionID)
	if err != nil {
		return CheckpointSnapshot{}, err
	}
	var expected *CheckpointSummary
	for i := range summaries {
		if summaries[i].ID == checkpointID {
			expected = &summaries[i]
			break
		}
	}
	if expected == nil {
		return CheckpointSnapshot{}, os.ErrNotExist
	}
	return s.loadCheckpointFile(sessionID, checkpointID, expected)
}

func (s *Store) loadCheckpointFile(
	sessionID string,
	checkpointID string,
	expected *CheckpointSummary,
) (CheckpointSnapshot, error) {
	path, err := s.checkpointPath(sessionID, checkpointID)
	if err != nil {
		return CheckpointSnapshot{}, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return CheckpointSnapshot{}, fmt.Errorf("find checkpoint snapshot: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCheckpointSnapshotBytes {
		return CheckpointSnapshot{}, fmt.Errorf("checkpoint snapshot is not a valid regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return CheckpointSnapshot{}, fmt.Errorf("read checkpoint snapshot: %w", err)
	}
	var payload checkpointFile
	if err := json.Unmarshal(data, &payload); err != nil {
		return CheckpointSnapshot{}, fmt.Errorf("decode checkpoint snapshot: %w", err)
	}
	if payload.Summary.ID != checkpointID || payload.Summary.SessionID != sessionID ||
		!json.Valid(payload.History) || len(payload.History) == 0 {
		return CheckpointSnapshot{}, fmt.Errorf("checkpoint snapshot metadata does not match its owner")
	}
	if expected != nil && payload.Summary != *expected {
		return CheckpointSnapshot{}, fmt.Errorf("checkpoint snapshot does not match its journal metadata")
	}
	for _, record := range payload.Transcript.Records {
		if record.Type != "user" && record.Type != "assistant" {
			return CheckpointSnapshot{}, fmt.Errorf("checkpoint transcript contains an unsupported record type")
		}
	}
	if payload.Summary.TranscriptMessages != len(payload.Transcript.Records) {
		return CheckpointSnapshot{}, fmt.Errorf("checkpoint transcript count does not match its metadata")
	}
	return CheckpointSnapshot{
		Summary:    payload.Summary,
		History:    append([]byte(nil), payload.History...),
		Transcript: payload.Transcript,
	}, nil
}

// RestoreConversation forks a new logical conversation generation from the
// selected immutable checkpoint. The previous Agentic journal and checkpoint
// files remain untouched; this does not roll back workspace or external effects.
func (s *Store) RestoreConversation(
	sessionID string,
	checkpointID string,
	lastOperationID string,
) (string, CheckpointSnapshot, error) {
	if !validID(sessionID) || !validID(checkpointID) {
		return "", CheckpointSnapshot{}, fmt.Errorf("invalid session or checkpoint ID")
	}
	if len(lastOperationID) > 128 || strings.IndexFunc(lastOperationID, func(r rune) bool {
		return r < 0x20 || r == 0x7f
	}) >= 0 {
		return "", CheckpointSnapshot{}, fmt.Errorf("restore operation ID is not a safe identifier")
	}
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()

	summaries, err := s.ListCheckpoints(sessionID)
	if err != nil {
		return "", CheckpointSnapshot{}, err
	}
	var expected *CheckpointSummary
	for i := range summaries {
		if summaries[i].ID == checkpointID {
			expected = &summaries[i]
			break
		}
	}
	if expected == nil {
		return "", CheckpointSnapshot{}, os.ErrNotExist
	}
	checkpoint, err := s.loadCheckpointFile(sessionID, checkpointID, expected)
	if err != nil {
		return "", CheckpointSnapshot{}, err
	}
	conversationID, err := newID()
	if err != nil {
		return "", CheckpointSnapshot{}, fmt.Errorf("create restored conversation generation: %w", err)
	}
	if err := s.Append(sessionID, Record{
		Type:                   "conversation_restore",
		ConversationID:         conversationID,
		CheckpointID:           checkpointID,
		CheckpointTitle:        checkpointTitle(checkpoint.Transcript),
		RestoreLastOperationID: lastOperationID,
	}); err != nil {
		return "", CheckpointSnapshot{}, fmt.Errorf("record restored conversation generation: %w", err)
	}
	return conversationID, checkpoint, nil
}

func checkpointTitle(transcript Transcript) string {
	for _, record := range transcript.Records {
		if record.Type == "user" {
			if title := sessionTitle(record.Content); title != "" {
				return title
			}
		}
	}
	return ""
}


// CheckpointRestoreState describes the most recent conversation fork for a
// logical session and whether the user has explicitly reviewed workspace state.
type CheckpointRestoreState struct {
	CheckpointID    string
	OperationID     string
	Reviewed        bool
}

func (s *Store) CheckpointRestoreState(sessionID string) (CheckpointRestoreState, error) {
	if !validID(sessionID) {
		return CheckpointRestoreState{}, fmt.Errorf("invalid session ID")
	}
	path := filepath.Join(s.dir, sessionID+".jsonl")
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := os.Open(path)
	if err != nil {
		return CheckpointRestoreState{}, fmt.Errorf("open session journal: %w", err)
	}
	defer file.Close()

	var state CheckpointRestoreState
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return CheckpointRestoreState{}, fmt.Errorf("decode checkpoint restore state: %w", err)
		}
		switch record.Type {
		case "conversation_reset":
			state = CheckpointRestoreState{}
		case "conversation_restore":
			state = CheckpointRestoreState{
				CheckpointID: record.CheckpointID,
				OperationID:  record.RestoreLastOperationID,
			}
		case "checkpoint_reviewed":
			if record.CheckpointID == state.CheckpointID &&
				record.RestoreLastOperationID == state.OperationID &&
				state.CheckpointID != "" {
				state.Reviewed = true
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return CheckpointRestoreState{}, fmt.Errorf("read checkpoint restore state: %w", err)
	}
	return state, nil
}

// AcknowledgeCheckpointReview persists the user's explicit review of the
// workspace and external state after restoring an earlier conversation.
func (s *Store) AcknowledgeCheckpointReview(
	sessionID string,
	checkpointID string,
	lastOperationID string,
) error {
	if !validID(sessionID) || !validID(checkpointID) {
		return fmt.Errorf("invalid session or checkpoint ID")
	}
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	state, err := s.CheckpointRestoreState(sessionID)
	if err != nil {
		return err
	}
	if state.CheckpointID != checkpointID || state.OperationID != lastOperationID {
		return fmt.Errorf("checkpoint review does not match the current restored generation")
	}
	if state.Reviewed {
		return nil
	}
	return s.Append(sessionID, Record{
		Type:                   "checkpoint_reviewed",
		CheckpointID:           checkpointID,
		RestoreLastOperationID: lastOperationID,
	})
}
