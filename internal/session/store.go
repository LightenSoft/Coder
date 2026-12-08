package session

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// CurrentTranscriptVersion identifies sessions that persist a complete, explicit
// user/assistant display transcript alongside the separate Agentic history.
const CurrentTranscriptVersion = 1

type Record struct {
	Type                   string             `json:"type"`
	SessionID              string             `json:"session_id"`
	OperationID            string             `json:"operation_id,omitempty"`
	CreatedAt              time.Time          `json:"created_at"`
	Workspace              string             `json:"workspace,omitempty"`
	Model                  string             `json:"model,omitempty"`
	Content                string             `json:"content,omitempty"`
	Status                 string             `json:"status,omitempty"`
	History                json.RawMessage    `json:"history,omitempty"`
	ConversationID         string             `json:"conversation_id,omitempty"`
	TranscriptVersion      int                `json:"transcript_version,omitempty"`
	EngineData             json.RawMessage    `json:"engine_data,omitempty"`
	CheckpointID           string             `json:"checkpoint_id,omitempty"`
	CheckpointTitle        string             `json:"checkpoint_title,omitempty"`
	RestoreLastOperationID string             `json:"restore_last_operation_id,omitempty"`
	Checkpoint             *CheckpointSummary `json:"checkpoint,omitempty"`
}

// Transcript contains visible chat records and the format version declared by
// the session metadata. It never contains Agentic tool protocol messages.
type Transcript struct {
	Version int
	Records []Record
}

type Summary struct {
	ID        string
	Title     string
	CreatedAt time.Time
	Workspace string
	Model     string
	Active    bool
	activeAt  time.Time
}

type Store struct {
	dir       string
	workspace string
	mu        sync.Mutex

	planEventMu sync.Mutex
	planSubs    map[uint64]chan PlanEvent
	nextPlanSub uint64

	checkpointMu sync.Mutex
}

func NewStore(baseDir, workspace string) (*Store, error) {
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return nil, fmt.Errorf("create sessions directory: %w", err)
	}
	hash := sha256.Sum256([]byte(filepath.Clean(workspace)))
	dir := filepath.Join(baseDir, hex.EncodeToString(hash[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create workspace session directory: %w", err)
	}
	return &Store{dir: dir, workspace: workspace, planSubs: make(map[uint64]chan PlanEvent)}, nil
}

// HarnessDirectory returns the private storage root used by Agentic's durable
// execution journal. It is workspace-scoped like the display transcript, but
// deliberately lives below a separate directory so the two formats cannot be
// confused or overwrite one another.
func (s *Store) HarnessDirectory() string {
	return filepath.Join(s.dir, "agentic")
}

func (s *Store) New(model string) (string, error) {
	// A workspace has one current session. Persist and activate the new
	// session before retiring the old one so a failed create cannot strand the
	// workspace with no recoverable active session. Its newest activation
	// record wins if the process stops between these append-only updates.
	summaries, err := s.List()
	if err != nil {
		return "", fmt.Errorf("list existing sessions: %w", err)
	}

	id, err := newID()
	if err != nil {
		return "", err
	}
	if err := s.Append(id, Record{Type: "session", Workspace: s.workspace, Model: model, TranscriptVersion: CurrentTranscriptVersion}); err != nil {
		return "", err
	}
	if err := s.Append(id, Record{Type: "session_state", Status: "active"}); err != nil {
		return "", err
	}
	for _, summary := range summaries {
		if summary.Active {
			if err := s.MarkInactive(summary.ID); err != nil {
				return "", fmt.Errorf("retire previous session %q: %w", summary.ID, err)
			}
		}
	}
	return id, nil
}

// ActiveSession returns the most recently activated session that has not
// been explicitly retired. Sessions created before lifecycle tracking are
// considered active for backwards-compatible recovery.
func (s *Store) ActiveSession() (Summary, bool, error) {
	summaries, err := s.List()
	if err != nil {
		return Summary{}, false, err
	}
	var current Summary
	found := false
	for _, summary := range summaries {
		newerActivation := summary.activeAt.After(current.activeAt) ||
			(summary.activeAt.Equal(current.activeAt) && summary.CreatedAt.After(current.CreatedAt))
		if summary.Active && (!found || newerActivation) {
			current = summary
			found = true
		}
	}
	return current, found, nil
}

// SetModel appends the model currently used by this session. The original
// session record remains immutable; List applies the latest model update when
// constructing the session summary.
func (s *Store) SetModel(id, model string) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	model = strings.TrimSpace(model)
	if model == "" || len(model) > 512 || strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return fmt.Errorf("model must be a non-empty value no longer than 512 bytes")
	}
	if _, err := os.Stat(filepath.Join(s.dir, id+".jsonl")); err != nil {
		return fmt.Errorf("find session %q: %w", id, err)
	}
	return s.Append(id, Record{Type: "session_model", Model: model})
}

// MarkActive makes id the current workspace session and retires any previous
// active session. It is used when the user explicitly resumes an older session.
func (s *Store) MarkActive(id string) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	if _, err := os.Stat(filepath.Join(s.dir, id+".jsonl")); err != nil {
		return fmt.Errorf("find session %q: %w", id, err)
	}
	summaries, err := s.List()
	if err != nil {
		return fmt.Errorf("list existing sessions: %w", err)
	}
	// Promote the selected session first. If the process crashes before
	// retiring the previous active session, ActiveSession uses this newest
	// activation record to select the user's intended session on restart.
	if err := s.Append(id, Record{Type: "session_state", Status: "active"}); err != nil {
		return err
	}
	for _, summary := range summaries {
		if summary.Active && summary.ID != id {
			if err := s.MarkInactive(summary.ID); err != nil {
				return fmt.Errorf("retire previous session %q: %w", summary.ID, err)
			}
		}
	}
	return nil
}

// MarkInactive retires a session from automatic startup recovery. Its complete
// transcript and durable Agentic journal are retained for /resume <id>.
func (s *Store) MarkInactive(id string) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	if _, err := os.Stat(filepath.Join(s.dir, id+".jsonl")); err != nil {
		return fmt.Errorf("find session %q: %w", id, err)
	}
	return s.Append(id, Record{Type: "session_state", Status: "inactive"})
}

// LoadConversationID returns the Agentic journal ID for the current
// conversation generation. Existing sessions default to their logical session
// ID, preserving compatibility with journals created before generation resets.
func (s *Store) LoadConversationID(id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("invalid session id")
	}
	f, err := os.Open(filepath.Join(s.dir, id+".jsonl"))
	if err != nil {
		return "", fmt.Errorf("open session %q: %w", id, err)
	}
	defer f.Close()

	conversationID := id
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			continue
		}
		if (record.Type == "conversation_reset" || record.Type == "conversation_restore") &&
			validID(record.ConversationID) {
			conversationID = record.ConversationID
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("read conversation generation: %w", err)
	}
	return conversationID, nil
}

// ResetConversation starts a new Agentic conversation generation while
// retaining the logical Coder session and its plan/workflow files. Previous
// transcript and history records remain append-only but are hidden by the
// reset marker; the previous Agentic journal remains available for audit.
func (s *Store) ResetConversation(id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("invalid session id")
	}
	if _, err := os.Stat(filepath.Join(s.dir, id+".jsonl")); err != nil {
		return "", fmt.Errorf("find session %q: %w", id, err)
	}
	conversationID, err := newID()
	if err != nil {
		return "", fmt.Errorf("create conversation generation: %w", err)
	}
	if err := s.Append(id, Record{Type: "conversation_reset", ConversationID: conversationID}); err != nil {
		return "", err
	}
	return conversationID, nil
}

func (s *Store) Append(id string, record Record) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appendLocked(id, record)
}

// AppendSessionTitle persists the display title associated with an accepted
// operation without adding a partial user-only row to the visible chat transcript.
// Operation IDs make retries idempotent after durable operation acceptance.
func (s *Store) AppendSessionTitle(id, operationID, prompt string) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	operationID = strings.TrimSpace(operationID)
	if operationID == "" || len(operationID) > 128 || strings.IndexFunc(operationID, unicode.IsControl) >= 0 {
		return fmt.Errorf("operation ID must be a non-empty value no longer than 128 bytes")
	}
	if strings.TrimSpace(prompt) == "" || !utf8.ValidString(prompt) || len(prompt) > 1024*1024 {
		return fmt.Errorf("prompt must be non-empty valid UTF-8 and no larger than 1 MiB")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	path := filepath.Join(s.dir, id+".jsonl")
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open session %q: %w", id, err)
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var existing Record
		if json.Unmarshal(scanner.Bytes(), &existing) == nil &&
			existing.Type == "session_title" && existing.OperationID == operationID {
			_ = f.Close()
			return nil
		}
	}
	scanErr := scanner.Err()
	closeErr := f.Close()
	if scanErr != nil {
		return fmt.Errorf("read session prompts: %w", scanErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close session journal: %w", closeErr)
	}

	return s.appendLocked(id, Record{
		Type:        "session_title",
		OperationID: operationID,
		Content:     sessionTitle(prompt),
	})
}

func (s *Store) appendLocked(id string, record Record) error {
	record.SessionID = id
	record.CreatedAt = time.Now().UTC()
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode session record: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.dir, id+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}
	if _, err = f.Write(append(data, '\n')); err != nil {
		_ = f.Close()
		return fmt.Errorf("append session record: %w", err)
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync session: %w", err)
	}
	return f.Close()
}

// AppendOperationRecord adds one versioned engine operation snapshot to the
// owning session's append-only journal. The operation manager owns the record
// schema; the session store treats its payload as opaque JSON.
func (s *Store) AppendOperationRecord(sessionID string, data json.RawMessage) error {
	if !validID(sessionID) {
		return fmt.Errorf("invalid session id")
	}
	if !json.Valid(data) || len(data) > 16*1024*1024 {
		return fmt.Errorf("operation record must be valid JSON and no larger than 16 MiB")
	}
	path := filepath.Join(s.dir, sessionID+".jsonl")
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("find session %q: %w", sessionID, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("session %q journal is not a regular file", sessionID)
	}
	return s.Append(sessionID, Record{
		Type:       "engine_operation",
		EngineData: append(json.RawMessage(nil), data...),
	})
}

// LoadOperationRecords returns all opaque engine operation records for this
// workspace. Malformed session records fail closed so an idempotency key
// cannot be forgotten and accidentally start duplicate work after restart.
func (s *Store) LoadOperationRecords() ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("list workspace session records: %w", err)
	}
	var records []json.RawMessage
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("open session journal %q: %w", entry.Name(), err)
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
		line := 0
		for scanner.Scan() {
			line++
			var record Record
			if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
				_ = file.Close()
				return nil, fmt.Errorf("decode session journal %s:%d: %w", entry.Name(), line, err)
			}
			if record.Type != "engine_operation" {
				continue
			}
			sessionID := strings.TrimSuffix(entry.Name(), ".jsonl")
			if !validID(sessionID) || record.SessionID != sessionID {
				_ = file.Close()
				return nil, fmt.Errorf("session journal %s:%d has a mismatched session ID", entry.Name(), line)
			}
			if !json.Valid(record.EngineData) {
				_ = file.Close()
				return nil, fmt.Errorf("session journal %s:%d has an invalid engine operation payload", entry.Name(), line)
			}
			records = append(records, append(json.RawMessage(nil), record.EngineData...))
		}
		scanErr := scanner.Err()
		closeErr := file.Close()
		if scanErr != nil {
			return nil, fmt.Errorf("read session journal %q: %w", entry.Name(), scanErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close session journal %q: %w", entry.Name(), closeErr)
		}
	}
	return records, nil
}

func (s *Store) SaveHistory(id string, history []byte) error {
	if !json.Valid(history) {
		return fmt.Errorf("history is not valid JSON")
	}
	return s.Append(id, Record{Type: "history", History: json.RawMessage(history)})
}

func (s *Store) LoadHistory(id string) ([]byte, error) {
	if !validID(id) {
		return nil, fmt.Errorf("invalid session id")
	}
	f, err := os.Open(filepath.Join(s.dir, id+".jsonl"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var latest json.RawMessage
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			continue
		}
		switch record.Type {
		case "conversation_reset":
			latest = nil
		case "conversation_restore":
			checkpoint, loadErr := s.loadCheckpointFile(id, record.CheckpointID, nil)
			if loadErr != nil {
				return nil, fmt.Errorf("load restored conversation checkpoint: %w", loadErr)
			}
			latest = append(latest[:0], checkpoint.History...)
		case "history":
			if len(record.History) > 0 {
				latest = append(latest[:0], record.History...)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read session history: %w", err)
	}
	if len(latest) == 0 {
		return nil, nil
	}
	return latest, nil
}

// LoadTranscript returns only user-visible chat records in their original
// append order. Agentic protocol history remains separate and is loaded through
// LoadHistory; tool activity is never included in this transcript.
func (s *Store) LoadTranscript(id string) (Transcript, error) {
	if !validID(id) {
		return Transcript{}, fmt.Errorf("invalid session id")
	}
	f, err := os.Open(filepath.Join(s.dir, id+".jsonl"))
	if err != nil {
		return Transcript{}, err
	}
	defer f.Close()

	var transcript Transcript
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var record Record
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			continue
		}
		switch record.Type {
		case "session":
			if record.TranscriptVersion > transcript.Version {
				transcript.Version = record.TranscriptVersion
			}
		case "conversation_reset":
			transcript.Records = nil
		case "conversation_restore":
			checkpoint, loadErr := s.loadCheckpointFile(id, record.CheckpointID, nil)
			if loadErr != nil {
				return Transcript{}, fmt.Errorf("load restored conversation checkpoint: %w", loadErr)
			}
			transcript = checkpoint.Transcript
		case "user", "assistant":
			transcript.Records = append(transcript.Records, record)
		}
	}
	if err := scanner.Err(); err != nil {
		return Transcript{}, fmt.Errorf("read session transcript: %w", err)
	}
	return transcript, nil
}

func (s *Store) List() ([]Summary, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var summaries []Summary
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		f, err := os.Open(filepath.Join(s.dir, entry.Name()))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1024*1024)
		var summary Summary
		for scanner.Scan() {
			var record Record
			if json.Unmarshal(scanner.Bytes(), &record) != nil {
				continue
			}
			switch record.Type {
			case "session":
				if summary.ID == "" {
					// Before lifecycle tracking existed, the latest session was
					// implicitly the current one. Keep that behavior on upgrade.
					summary = Summary{ID: id, CreatedAt: record.CreatedAt, Workspace: record.Workspace, Model: record.Model, Active: true, activeAt: record.CreatedAt}
				}
			case "session_model":
				if summary.ID != "" && strings.TrimSpace(record.Model) != "" {
					summary.Model = record.Model
				}
			case "conversation_reset":
				// A new conversation generation starts without the prior title.
				if summary.ID != "" {
					summary.Title = ""
				}
			case "conversation_restore":
				// The restored conversation keeps the title at the selected checkpoint.
				if summary.ID != "" {
					summary.Title = record.CheckpointTitle
				}
			case "session_title", "user":
				if summary.ID != "" && summary.Title == "" {
					summary.Title = sessionTitle(record.Content)
				}
			case "session_state":
				if summary.ID != "" {
					summary.Active = record.Status == "active"
					summary.activeAt = record.CreatedAt
				}
			}
		}
		_ = f.Close()
		if summary.ID != "" {
			summaries = append(summaries, summary)
		}
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].CreatedAt.After(summaries[j].CreatedAt) })
	return summaries, nil
}

func newID() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func validID(id string) bool {
	if len(id) != 24 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// sessionTitle derives a concise, display-only title from the first user
// request in the current conversation generation. It intentionally avoids an
// LLM call and therefore adds no latency or token cost to session listing.
func sessionTitle(prompt string) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			if unicode.IsSpace(r) {
				return ' '
			}
			return -1
		}
		return r
	}, prompt)
	title := strings.Join(strings.Fields(clean), " ")
	const maxRunes = 88
	runes := []rune(title)
	if len(runes) > maxRunes {
		title = strings.TrimRight(string(runes[:maxRunes-1]), " ,;:-") + "…"
	}
	return title
}
