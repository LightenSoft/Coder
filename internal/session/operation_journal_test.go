package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestOperationJournalRoundTripsOpaqueRecords(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}

	want := json.RawMessage(`{"version":1,"operation":{"id":"op_test"}}`)
	if err := store.AppendOperationRecord(sessionID, want); err != nil {
		t.Fatalf("AppendOperationRecord() error = %v", err)
	}
	got, err := store.LoadOperationRecords()
	if err != nil {
		t.Fatalf("LoadOperationRecords() error = %v", err)
	}
	if len(got) != 1 || string(got[0]) != string(want) {
		t.Fatalf("operation records = %q, want %q", got, want)
	}
}

func TestOperationJournalRequiresExistingSession(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendOperationRecord("0123456789abcdef01234567", json.RawMessage(`{}`)); err == nil {
		t.Fatal("AppendOperationRecord() must reject an unknown session")
	}
}

func TestOperationJournalFailsClosedOnCorruptSessionRecord(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.dir, sessionID+".jsonl")
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("not-json\n"); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadOperationRecords(); err == nil {
		t.Fatal("LoadOperationRecords() must fail closed on a corrupt session journal")
	}
}

func TestOperationJournalRejectsMismatchedSessionOwnership(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	record := Record{
		Type: "engine_operation", SessionID: "fedcba9876543210fedcba98",
		EngineData: json.RawMessage(`{"version":1}`),
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.dir, sessionID+".jsonl")
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadOperationRecords(); err == nil {
		t.Fatal("LoadOperationRecords() must reject a journal entry owned by another session")
	}
}
