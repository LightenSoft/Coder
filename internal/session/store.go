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
)

// CurrentTranscriptVersion identifies sessions that persist a complete, explicit
// user/assistant display transcript alongside the separate Agentic history.
const CurrentTranscriptVersion = 1

type Record struct {
	Type              string          `json:"type"`
	SessionID         string          `json:"session_id"`
	CreatedAt         time.Time       `json:"created_at"`
	Workspace         string          `json:"workspace,omitempty"`
	Model             string          `json:"model,omitempty"`
	Content           string          `json:"content,omitempty"`
	Status            string          `json:"status,omitempty"`
	History           json.RawMessage `json:"history,omitempty"`
	TranscriptVersion int             `json:"transcript_version,omitempty"`
}

// Transcript contains visible chat records and the format version declared by
// the session metadata. It never contains Agentic tool protocol messages.
type Transcript struct {
	Version int
	Records []Record
}

type Summary struct {
	ID        string
	CreatedAt time.Time
	Workspace string
	Model     string
}

type Store struct {
	dir       string
	workspace string
	mu        sync.Mutex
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
	return &Store{dir: dir, workspace: workspace}, nil
}

func (s *Store) New(model string) (string, error) {
	id, err := newID()
	if err != nil {
		return "", err
	}
	return id, s.Append(id, Record{Type: "session", Workspace: s.workspace, Model: model, TranscriptVersion: CurrentTranscriptVersion})
}

func (s *Store) Append(id string, record Record) error {
	if !validID(id) {
		return fmt.Errorf("invalid session id")
	}
	record.SessionID = id
	record.CreatedAt = time.Now().UTC()
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode session record: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
		if record.Type == "history" && len(record.History) > 0 {
			latest = append(latest[:0], record.History...)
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
			if json.Unmarshal(scanner.Bytes(), &record) == nil && record.Type == "session" {
				summary = Summary{ID: id, CreatedAt: record.CreatedAt, Workspace: record.Workspace, Model: record.Model}
				break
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
