package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func TestHarnessDirectoryIsWorkspaceScopedAndSeparateFromTranscript(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}

	harnessDir := store.HarnessDirectory()
	if harnessDir == store.dir {
		t.Fatal("harness journal directory must not be the display transcript directory")
	}
	if filepath.Dir(harnessDir) != store.dir || filepath.Base(harnessDir) != "agentic" {
		t.Fatalf("harness directory = %q, want an agentic child of %q", harnessDir, store.dir)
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

func TestActiveSessionSurvivesStoreReopenAndNewSessionRetiresPrevious(t *testing.T) {
	base := t.TempDir()
	workspace := "/workspace/project"
	store, err := NewStore(base, workspace)
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}

	reopened, err := NewStore(base, workspace)
	if err != nil {
		t.Fatal(err)
	}
	active, ok, err := reopened.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || active.ID != firstID {
		t.Fatalf("active session = %#v, found=%t; want %q", active, ok, firstID)
	}

	secondID, err := reopened.New("test-model-2")
	if err != nil {
		t.Fatal(err)
	}
	active, ok, err = reopened.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || active.ID != secondID {
		t.Fatalf("active session = %#v, found=%t; want %q", active, ok, secondID)
	}

	summaries, err := reopened.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, summary := range summaries {
		if summary.ID == firstID && summary.Active {
			t.Fatal("starting a new session must retire the previous active session")
		}
	}
}

func TestMarkActiveSwitchesCurrentSessionAndKeepsHistory(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	firstID, err := store.New("first")
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := store.New("second")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkActive(firstID); err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || active.ID != firstID {
		t.Fatalf("active session = %#v, found=%t; want %q", active, ok, firstID)
	}
	if _, err := store.LoadTranscript(secondID); err != nil {
		t.Fatalf("retiring a session must preserve its transcript: %v", err)
	}
}

func TestLegacySessionWithoutLifecycleRecordRemainsRecoverable(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := newID()
	if err != nil {
		t.Fatal(err)
	}
	legacyRecord, err := json.Marshal(Record{Type: "session", SessionID: id, CreatedAt: time.Now().UTC(), Workspace: store.workspace})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.dir, id+".jsonl"), append(legacyRecord, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || active.ID != id {
		t.Fatalf("legacy active session = %#v, found=%t; want %q", active, ok, id)
	}
}

func TestMostRecentlyActivatedSessionWinsDuringInterruptedSwitch(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	olderID, err := store.New("older-model")
	if err != nil {
		t.Fatal(err)
	}
	newerID, err := store.New("newer-model")
	if err != nil {
		t.Fatal(err)
	}

	// Marking the older saved session active is the first durable step in
	// MarkActive. A crash here leaves both sessions marked active; the newest
	// activation record must still win over the newer session's CreatedAt.
	if err := store.Append(olderID, Record{Type: "session_state", Status: "active"}); err != nil {
		t.Fatal(err)
	}
	active, ok, err := store.ActiveSession()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || active.ID != olderID {
		t.Fatalf("active session after interrupted switch = %#v, found=%t; want %q", active, ok, olderID)
	}
	if active.ID == newerID {
		t.Fatal("session creation time must not override a more recent explicit activation")
	}
}

func TestResetConversationStartsNewGenerationAndHidesPreviousContext(t *testing.T) {
	baseDir := t.TempDir()
	store, err := NewStore(baseDir, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}

	oldHistory := []byte(`{"messages":[{"role":"user","content":"old context"}]}`)
	if err := store.SaveHistory(id, oldHistory); err != nil {
		t.Fatal(err)
	}
	for _, record := range []Record{
		{Type: "user", Content: "Old request"},
		{Type: "assistant", Content: "Old response"},
	} {
		if err := store.Append(id, record); err != nil {
			t.Fatal(err)
		}
	}

	oldConversationID, err := store.LoadConversationID(id)
	if err != nil {
		t.Fatal(err)
	}
	if oldConversationID != id {
		t.Fatalf("initial conversation ID = %q, want logical session ID %q", oldConversationID, id)
	}

	newConversationID, err := store.ResetConversation(id)
	if err != nil {
		t.Fatalf("reset conversation: %v", err)
	}
	if newConversationID == oldConversationID || !validID(newConversationID) {
		t.Fatalf("new conversation ID = %q, want a distinct valid ID", newConversationID)
	}
	loadedConversationID, err := store.LoadConversationID(id)
	if err != nil {
		t.Fatal(err)
	}
	if loadedConversationID != newConversationID {
		t.Fatalf("loaded conversation ID = %q, want %q", loadedConversationID, newConversationID)
	}
	reopened, err := NewStore(baseDir, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	reopenedConversationID, err := reopened.LoadConversationID(id)
	if err != nil {
		t.Fatal(err)
	}
	if reopenedConversationID != newConversationID {
		t.Fatalf("conversation ID after store reopen = %q, want %q", reopenedConversationID, newConversationID)
	}

	history, err := store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 0 {
		t.Fatalf("history after reset = %s, want no prior model context", history)
	}
	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 0 {
		t.Fatalf("transcript after reset has %d records, want none", len(transcript.Records))
	}

	newHistory := []byte(`{"messages":[{"role":"user","content":"new context"}]}`)
	if err := store.Append(id, Record{Type: "user", Content: "New request"}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveHistory(id, newHistory); err != nil {
		t.Fatal(err)
	}
	history, err = store.LoadHistory(id)
	if err != nil {
		t.Fatal(err)
	}
	if string(history) != string(newHistory) {
		t.Fatalf("history after new conversation = %s, want %s", history, newHistory)
	}
	transcript, err = store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 1 || transcript.Records[0].Content != "New request" {
		t.Fatalf("transcript after new conversation = %#v, want only new request", transcript.Records)
	}
}

func TestListDerivesConciseTitleFromFirstUserRequest(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("openai/gpt-6-luna")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, Record{Type: "user", Content: "  Fix the   session   restore UX\nwith numbered choices  "}); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, Record{Type: "user", Content: "A later request must not replace the title"}); err != nil {
		t.Fatal(err)
	}

	summaries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 {
		t.Fatalf("got %d summaries, want 1", len(summaries))
	}
	if summaries[0].Title != "Fix the session restore UX with numbered choices" {
		t.Fatalf("session title = %q", summaries[0].Title)
	}
}

func TestAppendSessionTitleIsIdempotentAndDoesNotAlterTranscript(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}

	if err := store.AppendSessionTitle(id, "op-first", "  Start the   workspace\nsetup  "); err != nil {
		t.Fatal(err)
	}
	// Retrying an accepted operation must not duplicate its title metadata.
	if err := store.AppendSessionTitle(id, "op-first", "duplicate retry must be ignored"); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendSessionTitle(id, "op-second", "Add the next feature"); err != nil {
		t.Fatal(err)
	}

	journal, err := os.ReadFile(filepath.Join(store.dir, id+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	journalText := string(journal)
	if got := strings.Count(journalText, `"type":"session_title"`); got != 2 {
		t.Fatalf("session_title records = %d, want 2 after idempotent retry", got)
	}
	for _, operationID := range []string{"op-first", "op-second"} {
		if !strings.Contains(journalText, `"operation_id":"`+operationID+`"`) {
			t.Fatalf("session title journal is missing operation ID %q: %s", operationID, journalText)
		}
	}

	transcript, err := store.LoadTranscript(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(transcript.Records) != 0 {
		t.Fatalf("title metadata unexpectedly appeared in the chat transcript: %#v", transcript.Records)
	}

	summaries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].Title != "Start the workspace setup" {
		t.Fatalf("session summaries = %#v, want title from first accepted prompt", summaries)
	}
}

func TestListTitleFollowsLatestConversationGeneration(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, Record{Type: "user", Content: "Original request title"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ResetConversation(id); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(id, Record{Type: "user", Content: "Fresh conversation title"}); err != nil {
		t.Fatal(err)
	}

	summaries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].Title != "Fresh conversation title" {
		t.Fatalf("summaries = %#v, want title from current conversation generation", summaries)
	}
}

func TestSessionTitleIsBounded(t *testing.T) {
	title := sessionTitle(strings.Repeat("long ", 40))
	if got := len([]rune(title)); got > 88 {
		t.Fatalf("title length = %d runes, want at most 88", got)
	}
	if !strings.HasSuffix(title, "…") {
		t.Fatalf("truncated title should end with ellipsis, got %q", title)
	}
}

func TestStoreOperationJournalRoundTripsOpaqueRecords(t *testing.T) {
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

func TestStoreOperationJournalRejectsCorruptSessionRecord(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	sessionID, err := store.New("test-model")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(filepath.Join(store.dir, sessionID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("not-json\\n"); err != nil {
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

func TestSetModelUpdatesSessionSummaryWithoutRewritingSessionRecord(t *testing.T) {
	root := t.TempDir()
	store, err := NewStore(root, "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/qwen-old")
	if err != nil {
		t.Fatal(err)
	}

	if err := store.SetModel(id, "openai/gpt-new"); err != nil {
		t.Fatalf("SetModel() error = %v", err)
	}
	summaries, err := store.List()
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(summaries) != 1 || summaries[0].Model != "openai/gpt-new" {
		t.Fatalf("session summary = %#v, want updated model", summaries)
	}

	// Model changes are append-only session metadata, not a rewrite of the
	// original session creation record.
	transcriptPath := filepath.Join(store.dir, id+".jsonl")
	raw, err := os.ReadFile(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"model":"lm_studio/qwen-old"`) ||
		!strings.Contains(string(raw), `"type":"session_model"`) ||
		!strings.Contains(string(raw), `"model":"openai/gpt-new"`) {
		t.Fatalf("session records did not preserve both model revisions: %s", raw)
	}
}

func TestSetModelRejectsInvalidInput(t *testing.T) {
	store, err := NewStore(t.TempDir(), "/workspace/project")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.New("lm_studio/qwen")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, sessionID, model string
	}{
		{name: "invalid session ID", sessionID: "../escape", model: "openai/gpt"},
		{name: "empty model", sessionID: id, model: "  "},
		{name: "control character", sessionID: id, model: "openai/gpt\nsecret"},
		{name: "oversized model", sessionID: id, model: strings.Repeat("m", 513)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := store.SetModel(tc.sessionID, tc.model); err == nil {
				t.Fatal("SetModel() succeeded for invalid input")
			}
		})
	}
}
