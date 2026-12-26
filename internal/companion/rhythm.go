package companion

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SessionRhythm is a per-conversation override for how often the companion
// speaks and how a reply is laid out. A nil pointer (or empty quiet window)
// inherits the role-level and global defaults; a value overrides them for this
// conversation only.
type SessionRhythm struct {
	SessionID  string     `json:"session_id"`
	Proactive  *bool      `json:"proactive,omitempty"`
	QuietStart string     `json:"quiet_start,omitempty"`
	QuietEnd   string     `json:"quiet_end,omitempty"`
	MaxBubbles *int       `json:"max_bubbles,omitempty"`
	Stickers   *bool      `json:"stickers,omitempty"`
	Voice      *bool      `json:"voice,omitempty"`
	Revision   int        `json:"revision"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

// NewSessionRhythm returns an empty override for a conversation: everything is
// inherited until someone changes it.
func NewSessionRhythm(sessionID string) SessionRhythm {
	return SessionRhythm{SessionID: sessionID}
}

var (
	ErrRhythmInvalid  = errors.New("rhythm settings invalid")
	ErrRhythmConflict = errors.New("rhythm settings changed")
	ErrRhythmClosed   = errors.New("rhythm settings closed")
)

func validRhythm(r SessionRhythm) bool {
	if strings.TrimSpace(r.SessionID) == "" || len(r.SessionID) > 128 || strings.ContainsAny(r.SessionID, "\x00") {
		return false
	}
	if r.MaxBubbles != nil && (*r.MaxBubbles < 1 || *r.MaxBubbles > 3) {
		return false
	}
	if (r.QuietStart == "") != (r.QuietEnd == "") {
		return false
	}
	if r.QuietStart != "" {
		start, ok := clockMinute(r.QuietStart)
		if !ok {
			return false
		}
		end, ok := clockMinute(r.QuietEnd)
		if !ok || start == end {
			return false
		}
	}
	return true
}

// QuietWindowContains reports whether now falls inside a HH:MM–HH:MM quiet
// window, wrapping over midnight the same way the role-level setting does.
func QuietWindowContains(start, end string, now time.Time, location *time.Location) bool {
	a, aok := clockMinute(start)
	b, bok := clockMinute(end)
	if !aok || !bok || a == b {
		return false
	}
	if location == nil {
		location = time.Local
	}
	local := now.In(location)
	minute := local.Hour()*60 + local.Minute()
	if a < b {
		return minute >= a && minute < b
	}
	return minute >= a || minute < b
}

// RhythmStore is a tiny durable map keyed by session id. Like the other
// companion stores it keeps only overrides and reads nothing from models.
type RhythmStore struct {
	mu     sync.Mutex
	path   string
	items  map[string]SessionRhythm
	closed bool
}

type rhythmFile struct {
	Version int                      `json:"version"`
	Items   map[string]SessionRhythm `json:"items"`
}

// OpenRhythm reads dir/rhythm.json, creating nothing until the first write.
func OpenRhythm(dir string) (*RhythmStore, error) {
	store := &RhythmStore{path: filepath.Join(dir, "rhythm.json"), items: map[string]SessionRhythm{}}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	var file rhythmFile
	if err = json.Unmarshal(raw, &file); err != nil || file.Version != 1 {
		return nil, errors.New("invalid rhythm settings file")
	}
	for key, item := range file.Items {
		if item.SessionID != key || !validRhythm(item) || item.Revision < 1 {
			return nil, errors.New("invalid rhythm settings entry")
		}
		store.items[key] = item
	}
	return store, nil
}

func (s *RhythmStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// Get returns the override for one session, if there is one.
func (s *RhythmStore) Get(sessionID string) (SessionRhythm, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[sessionID]
	if !ok {
		return SessionRhythm{}, false
	}
	return item, true
}

func (s *RhythmStore) saveLocked() error {
	encoded, err := json.Marshal(rhythmFile{Version: 1, Items: s.items})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	temp := s.path + ".tmp"
	if err = os.WriteFile(temp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, s.path)
}

// Set replaces the whole override set for a session. revision is the value last
// read by the caller (0 for a session that has no override yet); a mismatch is
// rejected rather than overwriting a concurrent change.
func (s *RhythmStore) Set(sessionID string, revision int, next SessionRhythm) (SessionRhythm, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return SessionRhythm{}, ErrRhythmClosed
	}
	current, exists := s.items[sessionID]
	if (exists && current.Revision != revision) || (!exists && revision != 0) {
		return SessionRhythm{}, ErrRhythmConflict
	}
	next.SessionID = sessionID
	next.Revision = revision + 1
	now := time.Now().UTC()
	next.UpdatedAt = &now
	if !validRhythm(next) {
		return SessionRhythm{}, ErrRhythmInvalid
	}
	s.items[sessionID] = next
	if err := s.saveLocked(); err != nil {
		if exists {
			s.items[sessionID] = current
		} else {
			delete(s.items, sessionID)
		}
		return SessionRhythm{}, err
	}
	return next, nil
}

// Reset deletes the override and returns the session to inherited defaults.
func (s *RhythmStore) Reset(sessionID string, revision int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrRhythmClosed
	}
	current, exists := s.items[sessionID]
	if !exists {
		if revision == 0 {
			return nil
		}
		return ErrRhythmConflict
	}
	if current.Revision != revision {
		return ErrRhythmConflict
	}
	delete(s.items, sessionID)
	if err := s.saveLocked(); err != nil {
		s.items[sessionID] = current
		return err
	}
	return nil
}
