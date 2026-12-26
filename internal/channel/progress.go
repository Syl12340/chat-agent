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

// AcknowledgeDeliveryWithProgress records the confirmed bubble prefix and settles the
// delivery in one lock. Two separate calls could interleave with ClaimTimeout and
// leave a progress half written when the state had already moved. A signed late
// receipt for a delivery already marked unknown may still carry the real counts: they
// are recorded, but the delivery is never requeued.
func (s *Store) AcknowledgeDeliveryWithProgress(id, state string, confirmed, total int) error {
	if state != "sent" && state != "failed" && state != "unknown" {
		return ErrConflict
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	record, ok := s.state.Outbox[id]
	if !ok {
		record, ok = s.receipts.Outbox[id]
	}
	if !ok {
		if _, archived := s.receipts.Outbox[id]; archived {
			return ErrConflict
		}
		return ErrNotFound
	}
	if total == 0 && confirmed == 0 {
		// Legacy acknowledgements carry no new counts. Validate the inherited
		// prefix against the verdict too: 1/3 is neither sent nor unsent.
		confirmed, total = record.Confirmed, record.Planned
	}
	if total != 0 || confirmed != 0 {
		if total < 1 || total > MaxReplyBubbles || confirmed < 0 || confirmed > total ||
			state == "sent" && confirmed != total || state == "failed" && confirmed != 0 ||
			record.Planned != 0 && record.Planned != total || record.Confirmed > confirmed {
			return ErrConflict
		}
	}
	allowed := record.State == state || ValidOutboxTransition(record.State, state) ||
		record.State == "unknown" && (state == "sent" || state == "failed")
	if !allowed {
		return ErrConflict
	}
	if record.State == state && record.Confirmed == confirmed && record.Planned == total {
		return nil
	}
	previous := record
	record.State, record.Confirmed, record.Planned = state, confirmed, total
	record.UpdatedAt = time.Now().UTC()
	if state == "sent" || state == "failed" {
		record.Text = ""
	}
	s.state.Outbox[id] = record
	if err := s.saveLocked(); err != nil {
		s.state.Outbox[id] = previous
		return err
	}
	return nil
}

// Outbox returns the current record for one delivery, live or kept as a receipt.
// Read-only, for callers that need the recorded bubble counts after an ACK.
func (s *Store) Outbox(deliveryID string) (OutboxRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, ok := s.state.Outbox[deliveryID]; ok {
		return record, true
	}
	record, ok := s.receipts.Outbox[deliveryID]
	return record, ok
}

// Check the accepted inbox while the new turn is still being assembled.
func (s *Store) Interrupted(r OutboxRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.interruptedLocked(r, r.CreatedAt)
}

func (s *Store) interruptedLocked(r OutboxRecord, since time.Time) bool {
	if s.closed {
		return true
	}
	// A group is shared with people who were not addressed. Only a message from
	// the same speaker who started this answer can cancel it; an unrelated
	// participant must not. Private chats keep the original rule.
	speaker := ""
	if r.Conversation == "group" {
		for _, in := range s.state.Inbox {
			if in.RequestID == r.RequestID && in.Envelope != nil && in.Envelope.Sender.ID != "" {
				speaker = in.Envelope.Sender.ID
				break
			}
		}
	}
	for _, in := range s.state.Inbox {
		if !in.ReceivedAt.After(since) || in.AccountID != r.AccountID || in.TargetID != r.TargetID || in.Conversation != r.Conversation || in.Platform != r.Platform {
			continue
		}
		if r.Conversation == "group" && speaker != "" && (in.Envelope == nil || in.Envelope.Sender.ID != speaker) {
			continue
		}
		return true
	}
	return false
}
