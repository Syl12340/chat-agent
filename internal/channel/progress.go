package channel

import "time"

// RecordProgress commits only the confirmed prefix. If confirmation is lost,
// the delivery stays unknown and is never resumed by sending the prefix again.
func (s *Store) RecordProgress(id string, confirmed, total int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	r, ok := s.state.Outbox[id]
	if !ok {
		return ErrNotFound
	}
	if total < 1 || total > 8 || confirmed < 0 || confirmed > total || r.Confirmed > confirmed || r.Planned != 0 && r.Planned != total {
		return ErrConflict
	}
	if r.Confirmed == confirmed && r.Planned == total {
		return nil
	}
	if r.State != "sending" && r.State != "unknown" {
		return ErrConflict
	}
	before := r
	r.Confirmed, r.Planned = confirmed, total
	r.UpdatedAt = time.Now().UTC()
	s.state.Outbox[id] = r
	if err := s.saveLocked(); err != nil {
		s.state.Outbox[id] = before
		return err
	}
	return nil
}

// Check the accepted inbox while the new turn is still being assembled.
func (s *Store) Interrupted(r OutboxRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return true
	}
	for _, in := range s.state.Inbox {
		if in.ReceivedAt.After(r.CreatedAt) && in.AccountID == r.AccountID && in.TargetID == r.TargetID && in.Conversation == r.Conversation && in.Platform == r.Platform {
			return true
		}
	}
	return false
}
