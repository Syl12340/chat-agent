package localagent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"chat-agent/internal/storage"
)

type ReceiptStore struct {
	mu       sync.Mutex
	path     string
	receipts map[string]Receipt
	pending  map[string]string
}

type storedReceipts struct {
	Version int                `json:"version"`
	Items   map[string]Receipt `json:"receipts"`
	Pending map[string]string  `json:"pending,omitempty"`
}

func OpenReceiptStore(path string) (*ReceiptStore, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("local agent state path must be absolute")
	}
	s := &ReceiptStore{path: path, receipts: map[string]Receipt{}, pending: map[string]string{}}
	raw, err := os.ReadFile(path)
	if err == nil {
		var saved storedReceipts
		if json.Unmarshal(raw, &saved) == nil && saved.Version == 2 && saved.Items != nil {
			s.receipts = saved.Items
			if saved.Pending != nil {
				s.pending = saved.Pending
			}
		} else if json.Unmarshal(raw, &s.receipts) != nil || s.receipts == nil {
			return nil, errors.New("local agent receipt store is damaged")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *ReceiptStore) Get(id string) (Receipt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	receipt, ok := s.receipts[id]
	return receipt, ok
}

func (s *ReceiptStore) Put(receipt Receipt) error {
	return s.put(receipt, "")
}

func (s *ReceiptStore) put(receipt Receipt, scope string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := receipt.OperationID
	prior, existed := s.receipts[id]
	if existed && prior.RequestSHA256 != receipt.RequestSHA256 {
		return errors.New("operation receipt conflict")
	}
	oldScope := s.pending[id]
	s.receipts[id] = receipt
	if scope != "" && receipt.Status != "in_progress" {
		s.pending[id] = scope
	}
	var oldestID string
	var oldest Receipt
	if len(s.receipts) > 2048 {
		for id, value := range s.receipts {
			if s.pending[id] == "" && value.Status != "in_progress" && id != receipt.OperationID &&
				(oldestID == "" || value.CompletedAt.Before(oldest.CompletedAt)) {
				oldestID, oldest = id, value
			}
		}
		if oldestID != "" {
			delete(s.receipts, oldestID)
		}
	}
	var err error
	if len(s.receipts) > 2048 && !existed {
		err = errors.New("local receipt store is full of unconfirmed operations")
	} else {
		err = s.save()
	}
	if err != nil {
		if existed {
			s.receipts[id] = prior
		} else {
			delete(s.receipts, id)
		}
		if oldScope == "" {
			delete(s.pending, id)
		} else {
			s.pending[id] = oldScope
		}
		if oldestID != "" {
			s.receipts[oldestID] = oldest
		}
	}
	return err
}

func (s *ReceiptStore) pendingFor(scope string) []Receipt {
	s.mu.Lock()
	defer s.mu.Unlock()
	var result []Receipt
	for id, owner := range s.pending {
		if owner == scope {
			if receipt, ok := s.receipts[id]; ok {
				result = append(result, receipt)
			}
		}
	}
	return result
}

func (s *ReceiptStore) acknowledge(scope, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending[id] != scope {
		return nil
	}
	delete(s.pending, id)
	if err := s.save(); err != nil {
		s.pending[id] = scope
		return err
	}
	return nil
}

func (s *ReceiptStore) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return err
	}
	raw, err := json.Marshal(storedReceipts{Version: 2, Items: s.receipts, Pending: s.pending})
	if err != nil {
		return err
	}
	return storage.Replace(s.path, raw)
}
