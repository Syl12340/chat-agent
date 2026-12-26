package api

import (
	"context"
	"fmt"
	"log"
	"strings"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/probe"
)

const channelInterruptionNoteKind = "channel_interruption_note"

// latestInterruptedOutbox finds the most recent partially delivered reply for a
// channel-backed session across the adapters this server runs.
func (s *Server) latestInterruptedOutbox(sessionID string) (channelstore.OutboxRecord, bool) {
	var stores []*channelstore.Store
	if s.onebot != nil {
		stores = append(stores, s.onebot.store)
	}
	if s.qqofficial != nil {
		stores = append(stores, s.qqofficial.store)
	}
	if s.astrbot != nil {
		stores = append(stores, s.astrbot.store)
	}
	var best channelstore.OutboxRecord
	found := false
	for _, store := range stores {
		if store == nil {
			continue
		}
		if record, ok := store.LatestInterruptedOutbox(sessionID); ok {
			if !found || record.UpdatedAt.After(best.UpdatedAt) {
				best, found = record, true
			}
		}
	}
	return best, found
}

// claimChannelNote records that deliveryID's interruption note was used. The
// SQLite receipt ledger makes this survive a restart and never loses entries
// to a wholesale map reset; the in-memory map is the fallback when no store is
// available (or after a store error).
func (s *Server) claimChannelNote(deliveryID string) bool {
	if s.sqlite != nil {
		_, created, err := s.sqlite.RecordReceipt(context.Background(), deliveryID, channelInterruptionNoteKind,
			"interrupted-reply", "channel interruption note")
		if err == nil {
			return created
		}
		log.Printf("channel interruption note: receipt store unavailable, using memory: %v", err)
	}
	s.channelNoteMu.Lock()
	defer s.channelNoteMu.Unlock()
	if s.channelNoteUsed == nil {
		s.channelNoteUsed = map[string]bool{}
	}
	if s.channelNoteUsed[deliveryID] {
		return false
	}
	if len(s.channelNoteUsed) > 512 {
		s.channelNoteUsed = map[string]bool{}
	}
	s.channelNoteUsed[deliveryID] = true
	return true
}

// channelInterruptionNote describes, for the next turn's prompt, which bubbles
// of the previous multi-part reply really reached the chat before the person
// wrote again. It is consumed once: the next turn is the only one that should
// continue from that cut-off reply.
func (s *Server) channelInterruptionNote(sessionID string) string {
	record, ok := s.latestInterruptedOutbox(sessionID)
	if !ok || record.Confirmed < 1 || record.Planned <= record.Confirmed {
		return ""
	}
	parts := s.replyBubbles(record)
	if record.Confirmed > len(parts) {
		return ""
	}
	var sent []string
	for _, part := range parts[:record.Confirmed] {
		if text := strings.TrimSpace(part); text != "" {
			sent = append(sent, text)
		}
	}
	if len(sent) == 0 {
		return ""
	}
	summary := strings.Join(sent, " / ")
	if runes := []rune(summary); len(runes) > 400 {
		summary = string(runes[:400]) + "…"
	}
	note := fmt.Sprintf("\n## Previous reply was cut short\n\n"+
		"The previous multi-part reply was interrupted when the person wrote again: "+
		"%d of %d planned bubbles were confirmed sent; the remaining %d were NOT sent. "+
		"Already sent text (do not repeat it): %q. "+
		"Continue naturally from the person's new message: pick up their new thread, "+
		"do not repeat what was already sent, and do not assume the unsent part was seen.\n",
		record.Confirmed, record.Planned, record.Planned-record.Confirmed, summary)
	if !s.claimChannelNote(record.DeliveryID) {
		return ""
	}
	return note
}

// injectChannelContinuation adds the interruption note to the per-turn prompt
// config. Called only from the real turn-start path, never from compaction or
// other background work, so the note is consumed by the right turn.
func (s *Server) injectChannelContinuation(c *probe.Config, sessionID string) {
	note := s.channelInterruptionNote(sessionID)
	if note == "" {
		return
	}
	c.HostPrompt = strings.TrimSpace(c.HostPrompt + note)
}
