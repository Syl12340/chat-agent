package turns

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"chat-agent/internal/storage"
)

func (s *Store) archiveDir(id string) string {
	if s.archiveRoot != "" {
		return filepath.Join(s.archiveRoot, id, "turn-receipts")
	}
	return filepath.Join(s.dir, id+".receipts")
}

// Callers hold the store mutex and have already validated the session ID.
func (s *Store) archived(id string) (map[string]record, error) {
	if cached, ok := s.archives[id]; ok {
		return cached, nil
	}
	dir := s.archiveDir(id)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	items := make(map[string]record)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := readLedger(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if entry.Name() != fmt.Sprintf("%x.json", sha256.Sum256(raw)) {
			return nil, errors.New("turn receipt archive checksum mismatch")
		}
		page, _, err := decodeState(id, raw)
		if err != nil {
			return nil, fmt.Errorf("read archived turn receipts: %w", err)
		}
		for _, item := range page.Items {
			items[item.ID] = item
		}
	}
	s.archives[id] = items
	return items, nil
}

func (s *Store) archiveSettled(st *state, archived map[string]record) error {
	if len(st.Items) < 1024 {
		return nil
	}
	// Leave recent rows, all queued/running rows and their batch members live.
	end := len(st.Items) - 512
	for i, item := range st.Items[:end] {
		if item.Status == "queued" || item.Status == "running" {
			end = i
			break
		}
	}
	first := make(map[string]int)
	for i, item := range st.Items {
		if _, ok := first[item.BatchID]; item.BatchID != "" && !ok {
			first[item.BatchID] = i
		}
	}
	for i := len(st.Items) - 1; i >= end; i-- {
		if start, ok := first[st.Items[i].BatchID]; ok && start < end {
			end = start
		}
	}
	if end == 0 {
		return nil
	}
	page := state{Version: st.Version, SessionID: st.SessionID, Items: make([]record, 0, end)}
	for _, item := range st.Items[:end] {
		if _, saved := archived[item.ID]; saved {
			continue
		}
		// User and assistant messages stay in the history journal. Receipts
		// retain request identity, settlement and measured usage.
		item.Content, item.Text, item.ReasoningContent, item.Error = "", "", "", ""
		item.Tools, item.Images = nil, nil
		if item.ChannelReplyDigest == "" {
			item.StartIndex, item.EndIndex = 0, 0
		}
		item.Sequence = len(page.Items) + 1
		page.Items = append(page.Items, item)
	}
	if len(page.Items) != 0 {
		raw, err := json.Marshal(page)
		if err != nil {
			return err
		}
		dir := s.archiveDir(st.SessionID)
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if err := storage.SyncDir(filepath.Dir(dir)); err != nil {
			return err
		}
		// Write first. A crash may leave the same ID in both places; readers
		// prefer the live record and count it only once.
		path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256(raw)))
		if err := storage.ReplaceDurable(path, raw); err != nil {
			return err
		}
		for _, item := range page.Items {
			archived[item.ID] = item
		}
	}
	st.Items = st.Items[end:]
	for i := range st.Items {
		st.Items[i].Sequence = i + 1
	}
	return nil
}

// UsageSince scans receipts and live rows independently of transcript paging.
func (s *Store) UsageSince(id string, cutoff time.Time) ([]Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return nil, err
	}
	archived, err := s.archived(id)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(st.Items))
	var result []Turn
	add := func(t Turn) {
		if !t.CreatedAt.Before(cutoff) && t.Stats.Steps > 0 && (t.BatchID == "" || t.ID == t.BatchID) {
			result = append(result, Turn{ID: t.ID, Model: t.Model, Stats: t.Stats})
		}
	}
	for _, item := range st.Items {
		live[item.ID] = true
		add(item.Turn)
	}
	for id, item := range archived {
		if !live[id] {
			add(item.Turn)
		}
	}
	return result, nil
}
