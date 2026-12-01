package channel

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Bionic features are the character's optional habits, and every one of them is a
// per-chat decision. A small group may welcome stickers, daily check-ins and the
// occasional unprompted remark; a work group wants none of it. One global switch
// cannot express that, and guessing per group is how a bot ends up being muted.

// BionicFeatures is the set of habits switched on for one chat.
type BionicFeatures struct {
	// Coalesce merges consecutive messages from the same person into one turn.
	Coalesce bool `json:"coalesce"`
	// ChunkPacing sends an answer as several short bubbles with typing pauses.
	ChunkPacing bool `json:"chunk_pacing"`
	// GroupLurk keeps the character listening rather than answering every message.
	GroupLurk bool `json:"group_lurk"`
	// Stickers allows sending reaction images from the character's vault.
	Stickers bool `json:"stickers"`
	// Voice allows sending and understanding voice messages.
	Voice bool `json:"voice"`
	// ProactiveCare allows the character to start a conversation.
	ProactiveCare bool `json:"proactive_care"`
	// ReadonlyFeeds allows mentioning followed feeds as conversation material.
	ReadonlyFeeds bool `json:"readonly_feeds"`
}

// BionicScope names one chat. It mirrors ConversationKey without the role, because
// habits belong to the conversation rather than to which character answers in it.
type BionicScope struct {
	Platform         string `json:"platform"`
	AccountID        string `json:"account_id"`
	ConversationKind string `json:"conversation_kind"`
	ConversationID   string `json:"conversation_id"`
}

func (s BionicScope) key() string {
	return s.Platform + "|" + s.AccountID + "|" + s.ConversationKind + "|" + s.ConversationID
}

func (s BionicScope) valid() bool {
	if s.ConversationKind != "private" && s.ConversationKind != "group" {
		return false
	}
	for _, value := range []string{s.Platform, s.AccountID, s.ConversationID} {
		if strings.TrimSpace(value) == "" || len(value) > 64 || strings.ContainsAny(value, "|\x00") {
			return false
		}
	}
	return true
}

// DefaultBionicFeatures is what a chat gets before anyone configures it. A group
// starts listened-to rather than chatty, and it does not start conversations on its
// own: speaking first in a room full of people is a bigger claim than answering.
func DefaultBionicFeatures(scope string) BionicFeatures {
	if scope == "group" {
		return BionicFeatures{Coalesce: true, ChunkPacing: true, GroupLurk: true, Stickers: true}
	}
	return BionicFeatures{Coalesce: true, ChunkPacing: true, Stickers: true, Voice: true, ProactiveCare: true, ReadonlyFeeds: true}
}

// BionicSettings stores per-chat habits.
type BionicSettings struct {
	mu   sync.Mutex
	path string
	// items holds only chats that differ from the default; an untouched chat costs
	// nothing on disk and keeps inheriting better defaults later.
	items map[string]BionicFeatures
	dir   string
}

type bionicFile struct {
	Version int                        `json:"version"`
	Items   map[string]json.RawMessage `json:"items"`
	Scopes  map[string]BionicScope     `json:"scopes"`
}

// OpenBionicSettings reads the settings file in dir, creating nothing until the
// first write.
func OpenBionicSettings(dir string) (*BionicSettings, error) {
	settings := &BionicSettings{dir: dir, path: filepath.Join(dir, "bionic.json"), items: map[string]BionicFeatures{}}
	raw, err := os.ReadFile(settings.path)
	if errors.Is(err, os.ErrNotExist) {
		return settings, nil
	}
	if err != nil {
		return nil, err
	}
	var file bionicFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, errors.New("invalid bionic settings file")
	}
	if file.Version != 1 {
		return nil, errors.New("unsupported bionic settings version")
	}
	for key, body := range file.Items {
		scope, ok := file.Scopes[key]
		if !ok || !scope.valid() || scope.key() != key {
			return nil, errors.New("invalid bionic settings scope")
		}
		var features BionicFeatures
		if err := json.Unmarshal(body, &features); err != nil {
			return nil, errors.New("invalid bionic settings entry")
		}
		settings.items[key] = features
	}
	return settings, nil
}

// Get returns the habits for one chat, falling back to that scope's defaults.
func (s *BionicSettings) Get(scope BionicScope) BionicFeatures {
	defaults := DefaultBionicFeatures(scope.ConversationKind)
	if s == nil {
		return defaults
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if features, ok := s.items[scope.key()]; ok {
		return features
	}
	return defaults
}

// Set stores the habits for one chat.
func (s *BionicSettings) Set(scope BionicScope, features BionicFeatures) error {
	if !scope.valid() {
		return errors.New("invalid bionic settings scope")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, had := s.items[scope.key()]
	s.items[scope.key()] = features
	if err := s.save(); err != nil {
		if had {
			s.items[scope.key()] = previous
		} else {
			delete(s.items, scope.key())
		}
		return err
	}
	return nil
}

// Reset returns a chat to its defaults.
func (s *BionicSettings) Reset(scope BionicScope) error {
	if !scope.valid() {
		return errors.New("invalid bionic settings scope")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, had := s.items[scope.key()]
	if !had {
		return nil
	}
	delete(s.items, scope.key())
	if err := s.save(); err != nil {
		s.items[scope.key()] = previous
		return err
	}
	return nil
}

// Scopes lists the chats that have been configured, for a settings screen.
func (s *BionicSettings) Scopes() []BionicScope {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.items))
	for key := range s.items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	scopes := make([]BionicScope, 0, len(keys))
	for _, key := range keys {
		parts := strings.Split(key, "|")
		if len(parts) != 4 {
			continue
		}
		scopes = append(scopes, BionicScope{Platform: parts[0], AccountID: parts[1], ConversationKind: parts[2], ConversationID: parts[3]})
	}
	return scopes
}

// save writes the whole file. Callers hold the lock; a failure leaves the in-memory
// map to be repaired by the caller so disk and memory never disagree.
func (s *BionicSettings) save() error {
	file := bionicFile{Version: 1, Items: map[string]json.RawMessage{}, Scopes: map[string]BionicScope{}}
	for key := range s.items {
		parts := strings.Split(key, "|")
		if len(parts) != 4 {
			continue
		}
		scope := BionicScope{Platform: parts[0], AccountID: parts[1], ConversationKind: parts[2], ConversationID: parts[3]}
		body, err := json.Marshal(s.items[key])
		if err != nil {
			return err
		}
		file.Items[key] = body
		file.Scopes[key] = scope
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	temporary := s.path + ".tmp"
	if err := os.WriteFile(temporary, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, s.path)
}
