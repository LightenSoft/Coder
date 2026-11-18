package session

import (
	"encoding/json"
	"testing"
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
