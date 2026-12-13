package channel

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"chat-agent/internal/storage"
)

func receiptPage() diskState {
	return diskState{
		Version: storeVersion, Mappings: map[string]Mapping{},
		Inbox: map[string]InboxRecord{}, Outbox: map[string]OutboxRecord{},
	}
}

func settledInbox(record InboxRecord) bool {
	return record.State == "completed" || record.State == "failed"
}

func settledOutbox(record OutboxRecord) bool {
	return record.State == "sent" || record.State == "failed"
}

func (s *Store) loadReceipts() error {
	s.receipts = receiptPage()
	dir := filepath.Join(s.dir, "receipts")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		page, err := readReceiptPage(filepath.Join(dir, entry.Name()))
		if err != nil {
			return fmt.Errorf("read channel receipt page %s: %w", entry.Name(), err)
		}
		maps.Copy(s.receipts.Inbox, page.Inbox)
		maps.Copy(s.receipts.Outbox, page.Outbox)
	}
	return nil
}

func readReceiptPage(path string) (diskState, error) {
	file, err := os.Open(path)
	if err != nil {
		return diskState{}, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, storeMaxSize+1))
	if err != nil {
		return diskState{}, err
	}
	if len(raw) > storeMaxSize || filepath.Base(path) != fmt.Sprintf("%x.json", sha256.Sum256(raw)) {
		return diskState{}, errors.New("invalid channel receipt page checksum or size")
	}
	var page diskState
	if decodeState(raw, &page) != nil || !validState(page) || len(page.Mappings) != 0 {
		return diskState{}, errors.New("invalid channel receipt page")
	}
	for _, record := range page.Inbox {
		if !settledInbox(record) || record.Envelope != nil {
			return diskState{}, errors.New("invalid archived inbox receipt")
		}
	}
	for _, record := range page.Outbox {
		if !settledOutbox(record) || record.Text != "" {
			return diskState{}, errors.New("invalid archived outbox receipt")
		}
	}
	return page, nil
}

// archiveSettled holds the caller's store lock. Keep unresolved work in the
// active ledger and publish receipts before removing their active copies.
func (s *Store) archiveSettled(inbox bool) error {
	removed := receiptPage()
	page := receiptPage()
	if inbox {
		for id, record := range s.state.Inbox {
			if !settledInbox(record) {
				continue
			}
			removed.Inbox[id] = record
			if _, ok := s.receipts.Inbox[id]; !ok {
				record.Envelope = nil
				page.Inbox[id] = record
			}
		}
	} else {
		for id, record := range s.state.Outbox {
			if !settledOutbox(record) {
				continue
			}
			removed.Outbox[id] = record
			if _, ok := s.receipts.Outbox[id]; !ok {
				record.Text = ""
				page.Outbox[id] = record
			}
		}
	}
	if len(removed.Inbox)+len(removed.Outbox) == 0 {
		return ErrLimit
	}
	if len(page.Inbox)+len(page.Outbox) != 0 {
		if err := s.writeReceiptPage(page); err != nil {
			return err
		}
		maps.Copy(s.receipts.Inbox, page.Inbox)
		maps.Copy(s.receipts.Outbox, page.Outbox)
	}
	for id := range removed.Inbox {
		delete(s.state.Inbox, id)
	}
	for id := range removed.Outbox {
		delete(s.state.Outbox, id)
	}
	if err := s.saveLocked(); err != nil {
		maps.Copy(s.state.Inbox, removed.Inbox)
		maps.Copy(s.state.Outbox, removed.Outbox)
		return err
	}
	return nil
}

func (s *Store) writeReceiptPage(page diskState) error {
	raw, err := json.Marshal(page)
	if err != nil {
		return err
	}
	if len(raw) > storeMaxSize {
		return ErrLimit
	}
	dir := filepath.Join(s.dir, "receipts")
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := storage.SyncDir(s.dir); err != nil {
		return err
	}
	name := fmt.Sprintf("%x.json", sha256.Sum256(raw))
	return storage.ReplaceDurable(filepath.Join(dir, name), raw)
}
