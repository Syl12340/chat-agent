package api

import (
	"chat-agent/internal/channel"
	"chat-agent/internal/turns"
	"context"
	"errors"
	"log"
	"time"
)

func (s *Server) isolateArchive(id string, err error) error {
	var archive *channel.ReceiptError
	if !errors.As(err, &archive) {
		return err
	}
	for _, mapping := range archive.Mappings {
		if err := s.markChannelAudience(mapping.Key, mapping.SessionID); err != nil {
			return err
		}
	}
	if s.channelIssues == nil {
		s.channelIssues = make(map[string]string)
	}
	s.channelIssues[id] = "已暂停 · 投递回执归档无法读取，请检查备份并在修复后重启"
	log.Printf("%s paused: %v", id, archive)
	return nil
}

func (s *Server) deliveryAllowed(store *channel.Store, record channel.OutboxRecord) bool {
	mapping, ok := store.MappingForSession(record.SessionID)
	key := mapping.Key
	if !ok || key.Platform != record.Platform || key.AccountID != record.AccountID || key.ConversationKind != record.Conversation || key.ConversationID != record.TargetID {
		return false
	}
	if record.Conversation == "group" {
		return !record.Proactive
	}
	if record.Conversation != "private" || s.identities == nil {
		return false
	}
	if record.BindingVersion == 0 {
		if record.Proactive || s.turns == nil {
			return false
		}
		old, err := s.turns.Get(record.SessionID, record.RequestID)
		origin := old.Origin
		if err != nil || old.Status != "completed" || origin.Kind != "channel" || origin.Platform != record.Platform || origin.AccountID != record.AccountID || origin.ConversationKind != "private" || origin.ConversationID != record.TargetID {
			return false
		}
		identity, ok := s.identities.Resolve(record.Platform, record.AccountID, origin.SenderID)
		return ok && identity.PrincipalID == ownerPrincipalID && !identity.VerifiedAt.After(old.CreatedAt) && !identity.VerifiedAt.After(record.CreatedAt)
	}
	identity, ok := s.identities.Resolve(record.Platform, record.AccountID, record.RecipientID)
	return ok && identity.PrincipalID == ownerPrincipalID && identity.VerifiedAt.UnixNano() == record.BindingVersion
}

// Keep the inbox queued and the audience intact. Retrying an unverified
// action or losing the scope on the next startup would be unsafe.
func (s *Server) isolateLedger(id string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isolatedSessions == nil {
		s.isolatedSessions = map[string]bool{}
	}
	if !s.isolatedSessions[id] {
		s.isolatedSessions[id] = true
		log.Printf("channel reconciliation paused for session %q: %v", id, err)
	}
}

func (s *Server) reconcileChannel(store *channel.Store, observer TurnCompletionObserver) error {
	type batchKey struct{ session, root string }
	batches := map[batchKey]*TurnCompletion{}
	var ordered []*TurnCompletion
	for _, in := range store.QueuedInbox() {
		current, err := s.turns.Get(in.SessionID, in.RequestID)
		if err != nil && !errors.Is(err, turns.ErrNotFound) {
			s.isolateLedger(in.SessionID, err)
			continue
		}
		missing := func() error { return store.SetInboxState(in.EventID, "needs_attention", in.SessionID) }
		if err != nil {
			if err := missing(); err != nil {
				return err
			}
			continue
		}
		switch current.Status {
		case "failed", "canceled", "interrupted", "withdrawn":
			if err := store.FailRequests(in.SessionID, []string{in.RequestID}); err != nil {
				return err
			}
			continue
		case "completed":
		default:
			continue
		}
		root := current.BatchID
		if root == "" {
			root = current.ID
		}
		origin := current.Origin
		if origin.Kind != "channel" || origin.Platform != in.Platform || origin.AccountID != in.AccountID || origin.ConversationKind != in.Conversation || origin.ConversationID != in.TargetID || (in.RecipientID != "" && origin.SenderID != in.RecipientID) {
			if err := missing(); err != nil {
				return err
			}
			continue
		}
		key := batchKey{in.SessionID, root}
		batch := batches[key]
		if batch == nil {
			parent, err := s.turns.Get(in.SessionID, root)
			if err != nil && !errors.Is(err, turns.ErrNotFound) {
				s.isolateLedger(in.SessionID, err)
				continue
			}
			origin := parent.Origin
			mapping, ok := store.MappingForSession(in.SessionID)
			if err != nil || parent.Status != "completed" || !ok || origin.Kind != "channel" || origin.Platform != mapping.Key.Platform || origin.AccountID != mapping.Key.AccountID || origin.ConversationKind != mapping.Key.ConversationKind || origin.ConversationID != mapping.Key.ConversationID || origin.SenderID != current.Origin.SenderID {
				if err := missing(); err != nil {
					return err
				}
				continue
			}
			text := s.channelTurnText(in.SessionID, parent)
			if text == "" || !parent.MatchesChannelReply(text) {
				if err := missing(); err != nil {
					return err
				}
				continue
			}
			batch = &TurnCompletion{SessionID: in.SessionID, RequestID: root, RequestIDs: []string{root}, Origin: origin, Text: text, CompletedAt: time.Now().UTC()}
			batches[key] = batch
			ordered = append(ordered, batch)
		}
		if batch.Origin != current.Origin {
			if err := missing(); err != nil {
				return err
			}
			continue
		}
		if in.RequestID != root {
			batch.RequestIDs = append(batch.RequestIDs, in.RequestID)
		}
	}
	for _, batch := range ordered {
		s.mu.Lock()
		isolated := s.isolatedSessions[batch.SessionID]
		s.mu.Unlock()
		if isolated {
			continue
		}
		if err := observer.TurnCompleted(context.Background(), *batch); err != nil {
			return err
		}
	}
	return nil
}
