package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAppendAndLoadHistory(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	want := []byte(`{"messages":[]}`)
	if err := store.SaveHistory(id, want); err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("expected history")
	}
}

func TestLoadHistoryRejectsInvalidSessionID(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadHistory("../../outside"); err == nil {
		t.Fatal("expected invalid session ID to be rejected")
	}
}

func TestLoadTranscriptReturnsChatRecordsInOrder(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}

	want := []Record{
		{Type: "user", Content: "Inspect the project"},
		{Type: "assistant", Content: "I inspected the project."},
		{Type: "user", Content: "Now implement the fix"},
		{Type: "assistant", Content: "The fix is implemented.", Status: "complete"},
	}
	for _, record := range want {
		if err := store.Append(id, record); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SaveHistory(id, []byte(`{"messages":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, Record{Type: "tool_activity", Content: "run_command"}); err != nil {
		t.Fatal(err)
	}

	got, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != CurrentTranscriptVersion {
		t.Fatalf("transcript version = %d, want %d", got.Version, CurrentTranscriptVersion)
	}
	if len(got.Records) != len(want) {
		t.Fatalf("transcript length = %d, want %d", len(got.Records), len(want))
	}
	for i := range want {
		if got.Records[i].Type != want[i].Type || got.Records[i].Content != want[i].Content || got.Records[i].Status != want[i].Status {
			t.Errorf("transcript[%d] = %#v, want %#v", i, got.Records[i], want[i])
		}
	}
}

func TestLoadTranscriptRejectsInvalidSessionID(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadTranscript("../../outside"); err == nil {
		t.Fatal("expected invalid session ID to be rejected")
	}
}

func TestLoadTranscriptVersionDistinguishesLegacySessions(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if transcript.Version != CurrentTranscriptVersion {
		t.Fatalf("new session transcript version = %d, want %d", transcript.Version, CurrentTranscriptVersion)
	}
}

func TestLoadTranscriptTreatsMissingVersionAsLegacy(t *testing.T) {
	store, err := NewStore(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id, err := newID()
	if err != nil {
		t.Fatal(err)
	}
	legacyRecord := Record{Type: "session", SessionID: id, CreatedAt: time.Now().UTC()}
	data, err := json.Marshal(legacyRecord)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.dir, id+".jsonl"), append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if transcript.Version != 0 {
		t.Fatalf("legacy transcript version = %d, want 0", transcript.Version)
	}
}
