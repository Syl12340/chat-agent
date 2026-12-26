package api

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/channel/qqofficial"
)

// Structured answers and unsolicited notices stay atomic. Keep the same
// breakpoints across the app, the official QQ adapter and the AstrBot bridge.
func (s *Server) replyBubbles(record channelstore.OutboxRecord) []string {
	split := !record.Proactive
	if split && s.companion != nil {
		if sess, e := s.session(record.SessionID); e == nil {
			if profile, e := s.companion.Get(sess.RoleID()); e == nil {
				split = profile.Preferences.ReplyRhythm != "single"
			}
		}
	}
	if split {
		return s.clampReplyBubbles(record.SessionID, channelstore.RenderBubbles(record.Text))
	}
	text := strings.TrimSpace(channelstore.VisibleText(record.Text))
	if text == "" {
		return nil
	}
	return s.clampReplyBubbles(record.SessionID, []string{text})
}

func (s *Server) interruptedDelivery(store *channelstore.Store, r channelstore.OutboxRecord) bool {
	if store != nil && store.Interrupted(r) {
		return true
	}
	if s.turns == nil || r.CreatedAt.IsZero() {
		return false
	}
	items, _, err := s.turns.List(r.SessionID)
	if err != nil {
		return true
	}
	for _, t := range items {
		if t.CreatedAt.After(r.CreatedAt) && t.ID != r.RequestID && t.Status != "withdrawn" {
			return true
		}
	}
	return false
}

func (q *qqOfficialIntegration) deliver(r channelstore.OutboxRecord) string {
	parts := q.server.replyBubbles(r)
	if len(parts) == 0 {
		return "failed"
	}
	if r.ReplyTo == "" {
		parts = []string{strings.Join(parts, "\n\n")}
	}
	if q.server.interruptedDelivery(q.store, r) {
		log.Printf("QQ official reply cancelled before its first bubble: the person wrote again")
		return "failed"
	}
	for i, part := range parts {
		if i > 0 {
			if q.server.interruptedDelivery(q.store, r) {
				return "unknown"
			}
			timer := time.NewTimer(time.Duration(450+25*min(utf8.RuneCountInString(part), 54)) * time.Millisecond)
			select {
			case <-q.ctx.Done():
				timer.Stop()
				return "unknown"
			case <-timer.C:
			}
			if !q.server.deliveryAllowed(q.store, r) || q.server.interruptedDelivery(q.store, r) {
				return "unknown"
			}
		}
		_, err := q.adapter.Send(q.ctx, channelstore.Delivery{Sequence: i + 1, ID: r.DeliveryID, AccountID: r.AccountID, ConversationKind: r.Conversation, TargetID: r.TargetID, ReplyTo: r.ReplyTo, Text: part, Proactive: r.Proactive})
		if err != nil {
			if i == 0 && (errors.Is(err, qqofficial.ErrRejected) || errors.Is(err, qqofficial.ErrInvalidEvent)) {
				return "failed"
			}
			return "unknown"
		}
		if len(parts) > 1 && q.store.RecordProgress(r.DeliveryID, i+1, len(parts)) != nil {
			return "unknown"
		}
	}
	return "sent"
}

// Reactions are opt-in. Reserve the cooldown before sending to cover
// concurrent deliveries and uncertain acknowledgements. Never retry here.
func (o *oneBotIntegration) react(ctx context.Context, group, message string) {
	emoji := o.config.ReactionEmoji
	sender, ok := o.client.(interface {
		SendEmojiLike(context.Context, string, string) error
	})
	if !ok || group == "" || message == "" || emoji == "" || len(emoji) > 20 || strings.Trim(emoji, "0123456789") != "" {
		return
	}
	o.repliedMu.Lock()
	if o.repliedAt == nil {
		o.repliedAt = make(map[string]time.Time)
	}
	if time.Since(o.repliedAt[group]) < channelReplyCooldown {
		o.repliedMu.Unlock()
		return
	}
	o.repliedAt[group] = time.Now()
	o.repliedMu.Unlock()
	timeout, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_ = sender.SendEmojiLike(timeout, message, emoji)
}
