package api

import (
	"strings"
	"testing"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/probe"
)

// threeBubbleMarked uses the legacy explicit separator RenderBubbles reads.
const threeBubbleMarked = "第一句在这里说完|||第二句也在这里说完|||第三句还是在这里说完"

// seedOutbox creates one pending reply and moves it to the state a delivery
// leaves behind: "unknown" with the confirmed bubble count it really sent.
func seedOutbox(t *testing.T, store *channelstore.Store, sessionID, requestID string, confirmed, planned int, state string) channelstore.OutboxRecord {
	t.Helper()
	if _, _, err := store.CreateOutbox(sessionID, requestID, "20002", threeBubbleMarked); err != nil {
		t.Fatal(err)
	}
	claimed, ok, err := store.ClaimPending()
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if confirmed > 0 {
		if err := store.RecordProgress(claimed.DeliveryID, confirmed, planned); err != nil {
			t.Fatalf("record progress: %v", err)
		}
	}
	if err := store.SetOutboxState(claimed.DeliveryID, state); err != nil {
		t.Fatalf("set state: %v", err)
	}
	record, _ := store.Outbox(claimed.DeliveryID)
	return record
}

func newNoteStore(t *testing.T, s *Server) *channelstore.Store {
	t.Helper()
	_, store := qqTestIntegration(t, s)
	return store
}

// A reply that got 1 of 3 bubbles out before the person wrote again must say
// exactly that: the confirmed prefix, not the planned text.
func TestChannelInterruptionNoteNamesOnlyTheConfirmedPrefix(t *testing.T) {
	s := qqTestServer(t)
	store := newNoteStore(t, s)
	record := seedOutbox(t, store, "session-note", "req-note", 1, 3, "unknown")

	note := s.channelInterruptionNote("session-note")
	if note == "" {
		t.Fatal("no interruption note for a 1/3 interrupted reply")
	}
	if !strings.Contains(note, "1 of 3") || !strings.Contains(note, "remaining 2") {
		t.Fatalf("note does not state the real counts:\n%s", note)
	}
	parts := s.replyBubbles(record)
	if len(parts) != 3 {
		t.Fatalf("fixture split into %d bubbles, want 3: %q", len(parts), parts)
	}
	first := strings.TrimSpace(parts[0])
	if !strings.Contains(note, first) {
		t.Fatalf("note lost the confirmed bubble %q:\n%s", first, note)
	}
	for _, unsent := range parts[1:] {
		if strings.Contains(note, strings.TrimSpace(unsent)) {
			t.Fatalf("note quoted an unsent bubble %q:\n%s", unsent, note)
		}
	}
	// One interruption is fed back to exactly one next turn.
	if again := s.channelInterruptionNote("session-note"); again != "" {
		t.Fatalf("interruption note repeated: %q", again)
	}
}

func TestChannelInterruptionInjectsThroughTurnConfig(t *testing.T) {
	s := qqTestServer(t)
	store := newNoteStore(t, s)
	seedOutbox(t, store, "session-inject", "req-inject", 1, 3, "unknown")

	cfg := probe.DefaultConfig()
	s.injectChannelContinuation(&cfg, "session-inject")
	if !strings.Contains(cfg.HostPrompt, "1 of 3") || !strings.Contains(cfg.HostPrompt, "第一句在这里说完") {
		t.Fatalf("host prompt did not receive the note: %q", cfg.HostPrompt)
	}
	second := probe.DefaultConfig()
	s.injectChannelContinuation(&second, "session-inject")
	if second.HostPrompt != "" {
		t.Fatalf("note injected twice: %q", second.HostPrompt)
	}
	other := probe.DefaultConfig()
	s.injectChannelContinuation(&other, "session-unrelated")
	if other.HostPrompt != "" {
		t.Fatalf("note leaked to another session: %q", other.HostPrompt)
	}
}

// 0 of 3 then a definite failure: nothing reached the chat, so no note may
// pretend something did.
func TestChannelInterruptionFabricatesNothingForAFailedFirstBubble(t *testing.T) {
	s := qqTestServer(t)
	store := newNoteStore(t, s)
	seedOutbox(t, store, "session-failed", "req-failed", 0, 3, "failed")

	if note := s.channelInterruptionNote("session-failed"); note != "" {
		t.Fatalf("a 0/3 failed reply produced a sent-prefix note: %q", note)
	}
	cfg := probe.DefaultConfig()
	s.injectChannelContinuation(&cfg, "session-failed")
	if cfg.HostPrompt != "" {
		t.Fatalf("failed reply injected a note: %q", cfg.HostPrompt)
	}
}
