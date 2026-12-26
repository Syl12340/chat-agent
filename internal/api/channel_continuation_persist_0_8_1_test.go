package api

import (
	"context"
	"testing"

	"chat-agent/internal/sqlstore"
)

func TestChannelInterruptionNotePersistsAcrossRestart(t *testing.T) {
	s := qqTestServer(t)
	store := newNoteStore(t, s)
	record := seedOutbox(t, store, "session-persist", "req-persist", 1, 3, "unknown")

	if note := s.channelInterruptionNote("session-persist"); note == "" {
		t.Fatal("first interruption note was not produced")
	}

	// Simulate a process restart: the in-memory dedupe map is gone, SQLite is not.
	s.channelNoteMu.Lock()
	s.channelNoteUsed = nil
	s.channelNoteMu.Unlock()
	if again := s.channelInterruptionNote("session-persist"); again != "" {
		t.Fatalf("note was re-injected after a restart: %q", again)
	}

	// The receipt really lives in the SQLite file (a fresh handle sees it).
	other, err := sqlstore.Open(s.sqlite.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, ok, err := other.GetReceipt(context.Background(), channelInterruptionNoteKind, record.DeliveryID); err != nil || !ok {
		t.Fatalf("channel interruption receipt not persisted: ok=%v err=%v", ok, err)
	}
}
