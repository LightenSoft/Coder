package session

import (
	"bytes"
	"testing"
	"time"
)

func TestSaveListLoadAndRestoreConversationCheckpoint(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("provider/model")
	if err != nil {
		t.Fatal(err)
	}

	if err := store.Append(sessionID, Record{Type: "user", Content: "Inspect the repository"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(sessionID, Record{Type: "assistant", Content: "I inspected the repository.", Status: "complete"}); err != nil {
		t.Fatal(err)
	}
	history := []byte(`{"messages":[{"role":"user","content":"Inspect the repository"},{"role":"assistant","content":"I inspected the repository."}]}`)
	created, err := store.SaveCheckpoint(sessionID, "op_0001", history, 42, 2)
	if err != nil {
		t.Fatalf("SaveCheckpoint() error = %v", err)
	}
	if created.ID == "" || created.SessionID != sessionID || created.OperationID != "op_0001" ||
		created.JournalCursor != 42 || created.MessageCount != 2 || created.TranscriptMessages != 2 {
		t.Fatalf("checkpoint summary = %#v", created)
	}

	listed, err := store.ListCheckpoints(sessionID)
	if err != nil {
		t.Fatalf("ListCheckpoints() error = %v", err)
	}
	if len(listed) != 1 || listed[0] != created {
		t.Fatalf("listed checkpoints = %#v, want %#v", listed, []CheckpointSummary{created})
	}

	loaded, err := store.LoadCheckpoint(sessionID, created.ID)
	if err != nil {
		t.Fatalf("LoadCheckpoint() error = %v", err)
	}
	if !bytes.Equal(loaded.History, history) || len(loaded.Transcript.Records) != 2 ||
		loaded.Transcript.Records[0].Content != "Inspect the repository" ||
		loaded.Transcript.Records[1].Content != "I inspected the repository." {
		t.Fatalf("loaded checkpoint = %#v", loaded)
	}

	if err := store.Append(sessionID, Record{Type: "user", Content: "A later prompt"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(sessionID, Record{Type: "assistant", Content: "A later response", Status: "complete"}); err != nil {
		t.Fatal(err)
	}
	laterHistory := []byte(`{"messages":[{"role":"user","content":"later"}]}`)
	if _, err := store.SaveCheckpoint(sessionID, "op_0002", laterHistory, 91, 1); err != nil {
		t.Fatalf("save second checkpoint: %v", err)
	}

	newConversationID, restored, err := store.RestoreConversation(sessionID, created.ID, "op_0002")
	if err != nil {
		t.Fatalf("RestoreConversation() error = %v", err)
	}
	if newConversationID == sessionID {
		t.Fatal("restored conversation must use a new generation ID")
	}
	currentConversationID, err := store.LoadConversationID(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if currentConversationID != newConversationID {
		t.Fatalf("current conversation = %q, want %q", currentConversationID, newConversationID)
	}
	currentHistory, err := store.LoadHistory(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(currentHistory, history) {
		t.Fatalf("current history = %s, want selected checkpoint %s", currentHistory, history)
	}
	transcript, err := store.LoadTranscript(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 2 || transcript.Records[0].Content != "Inspect the repository" ||
		transcript.Records[1].Content != "I inspected the repository." {
		t.Fatalf("restored transcript = %#v", transcript.Records)
	}
	if restored.Summary.ID != created.ID {
		t.Fatalf("restored checkpoint ID = %q, want %q", restored.Summary.ID, created.ID)
	}

	review, err := store.CheckpointRestoreState(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if review.CheckpointID != created.ID || review.OperationID != "op_0002" || review.Reviewed {
		t.Fatalf("checkpoint restore state = %#v", review)
	}
	if err := store.AcknowledgeCheckpointReview(sessionID, created.ID, "stale-operation"); err == nil {
		t.Fatal("expected stale review acknowledgement to fail")
	}
	if err := store.AcknowledgeCheckpointReview(sessionID, created.ID, "op_0002"); err != nil {
		t.Fatalf("AcknowledgeCheckpointReview() error = %v", err)
	}
	review, err = store.CheckpointRestoreState(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !review.Reviewed {
		t.Fatal("checkpoint review acknowledgement was not persisted")
	}
	if err := store.AcknowledgeCheckpointReview(sessionID, created.ID, "op_0002"); err != nil {
		t.Fatalf("repeated acknowledgement should be idempotent: %v", err)
	}

	newest, err := store.ListCheckpoints(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(newest) != 2 || !newest[0].CreatedAt.After(newest[1].CreatedAt) {
		t.Fatalf("checkpoint list is not newest first: %#v", newest)
	}
}

func TestRestoreConversationRejectsForeignAndMissingCheckpoint(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.New("provider/model")
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.New("provider/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveCheckpoint(first, "op_1", []byte(`{"messages":[]}`), 0, 0); err != nil {
		t.Fatal(err)
	}
	checkpoints, err := store.ListCheckpoints(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(checkpoints) != 1 {
		t.Fatalf("checkpoint count = %d", len(checkpoints))
	}
	if _, _, err := store.RestoreConversation(second, checkpoints[0].ID, ""); err == nil {
		t.Fatal("expected checkpoint from another session to be rejected")
	}
	if _, err := store.LoadCheckpoint(first, "000000000000000000000000"); err == nil {
		t.Fatal("expected unknown checkpoint ID to be rejected")
	}
}

func TestSaveCheckpointRejectsInvalidHistoryAndUnsafeOperationIDs(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("provider/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveCheckpoint(sessionID, "op_1", []byte("{invalid"), 0, 0); err == nil {
		t.Fatal("expected invalid history to be rejected")
	}
	if _, err := store.SaveCheckpoint(sessionID, "bad\noperation", []byte(`{"messages":[]}`), 0, 0); err == nil {
		t.Fatal("expected unsafe operation ID to be rejected")
	}
}

func TestCheckpointRestoreStateResetsForNewConversationGeneration(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("provider/model")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveCheckpoint(sessionID, "op_1", []byte(`{"messages":[]}`), 1, 0); err != nil {
		t.Fatal(err)
	}
	checkpoints, err := store.ListCheckpoints(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RestoreConversation(sessionID, checkpoints[0].ID, "op_1"); err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeCheckpointReview(sessionID, checkpoints[0].ID, "op_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResetConversation(sessionID); err != nil {
		t.Fatal(err)
	}
	state, err := store.CheckpointRestoreState(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if state.CheckpointID != "" || state.Reviewed {
		t.Fatalf("conversation reset retained checkpoint review state: %#v", state)
	}
	if state.OperationID != "" {
		t.Fatal("conversation reset retained old restore operation ID")
	}
	_ = time.Now()
}
