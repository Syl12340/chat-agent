package api

import (
	"chat-agent/internal/channel"
	"chat-agent/internal/turns"
	"errors"
	"log"
	"slices"
)

// The durable turn is the work item. This list only tracks wakeups and is
// protected by the same mutex as runs and the worker aggregation boundary.
func (s *Server) waitForSlotLocked(id string) {
	if !slices.Contains(s.capacityQueue, id) {
		s.capacityQueue = append(s.capacityQueue, id)
	}
}

func (s *Server) drainCapacityLocked() {
	s.wakeReadyLocked()
	for !s.closing && s.canStartLocked() && len(s.capacityQueue) > 0 {
		id := s.capacityQueue[0]
		s.capacityQueue = s.capacityQueue[1:]
		sess := s.sessions[id]
		if sess == nil || s.runs[id] != nil || s.isolatedSessions[id] {
			continue
		}
		pending, paused, err := s.turns.HasQueued(id)
		if err != nil {
			log.Printf("cannot read waiting queue %q: %v", id, err)
			continue
		}
		if pending && !paused {
			s.startTurnWorkerLocked(id, sess)
		}
	}
}

func (s *Server) channelStores() []*channel.Store {
	var out []*channel.Store
	if s.onebot != nil {
		out = append(out, s.onebot.store)
	}
	if s.qqofficial != nil {
		out = append(out, s.qqofficial.store)
	}
	if s.astrbot != nil {
		out = append(out, s.astrbot.store)
	}
	return out
}

func queuedRoute(store *channel.Store, id string, t turns.Turn) bool {
	in, ok := store.InboxForRequest(id, t.ID)
	if !ok || in.State != "queued" || in.EventID != t.ID {
		return false
	}
	m, ok := store.MappingForSession(id)
	o := t.Origin
	return ok && m.State == "active" && o.Kind == "channel" && o.Platform == in.Platform && o.Platform == m.Key.Platform &&
		o.AccountID == in.AccountID && o.AccountID == m.Key.AccountID &&
		o.ConversationKind == in.Conversation && o.ConversationKind == m.Key.ConversationKind &&
		o.ConversationID == in.TargetID && o.ConversationID == m.Key.ConversationID &&
		o.SenderID == in.RecipientID && o.BindingVersion == in.BindingVersion
}

func (s *Server) restoreCapacityQueue() {
	seen := map[string]bool{}
	for _, store := range s.channelStores() {
		for _, in := range store.QueuedInbox() {
			id := in.SessionID
			if seen[id] {
				continue
			}
			seen[id] = true
			waiting, err := s.turns.WaitingTurns(id)
			if err != nil || len(waiting) == 0 {
				continue
			}
			valid := true
			for _, t := range waiting {
				if !queuedRoute(store, id, t) {
					valid = false
					break
				}
			}
			if !valid {
				if err := s.turns.Pause(id, true); err != nil {
					s.isolateLedger(id, err)
				}
				continue
			}
			if _, err := s.session(id); err != nil {
				continue
			}
			s.mu.Lock()
			s.waitForSlotLocked(id)
			s.mu.Unlock()
		}
	}
	s.mu.Lock()
	s.drainCapacityLocked()
	s.mu.Unlock()
}

func (s *Server) checkTurnIdentity(t turns.Turn) error {
	o := t.Origin
	if o.Kind != "channel" || o.ConversationKind != "private" {
		return nil
	}
	if s.identities != nil {
		owner, ok := s.identities.Resolve(o.Platform, o.AccountID, o.SenderID)
		if ok && owner.PrincipalID == ownerPrincipalID &&
			(o.BindingVersion == owner.VerifiedAt.UnixNano() || o.BindingVersion == 0 && !owner.VerifiedAt.After(t.CreatedAt)) {
			return nil
		}
	}
	return errors.New("private channel binding changed")
}

// Reject only the old binding. App messages remain independently runnable.
func (s *Server) rejectStaleBatch(id string, batch []turns.Turn) error {
	if err := s.turns.RejectStaleBatch(id, batch[0].ID); err != nil {
		return err
	}
	for _, store := range s.channelStores() {
		var ids []string
		for _, t := range batch {
			if in, ok := store.InboxForRequest(id, t.ID); ok && in.Platform == t.Origin.Platform && in.AccountID == t.Origin.AccountID && in.RecipientID == t.Origin.SenderID {
				ids = append(ids, t.ID)
			}
		}
		if len(ids) > 0 {
			if err := store.FailRequests(id, ids); err != nil {
				log.Printf("stale IM request awaiting reconciliation: %v", err)
			}
		}
	}
	return nil
}
