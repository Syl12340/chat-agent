package api

import (
	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChannelRecoveryAcrossDisplayWindow(t *testing.T) {
	s := qqTestServer(t)
	q, store := qqTestIntegration(t, s)
	envelope := qqEnvelope("root-event", "hello", "first")
	mapping, sess, err := q.ensureSession(envelope)
	if err != nil {
		t.Fatal(err)
	}
	id := mapping.SessionID
	owner, _ := s.identities.Resolve(envelope.Platform, envelope.AccountID, envelope.Sender.ID)
	origin := turns.TurnOrigin{Kind: "channel", Platform: envelope.Platform, AccountID: envelope.AccountID, ConversationKind: "private", ConversationID: envelope.Conversation.ID, SenderID: envelope.Sender.ID}
	for _, event := range []string{"root-event", "second-event"} {
		in := qqEnvelope(event, "hello", event)
		if _, _, err := store.AcceptBound(in, event, owner.VerifiedAt.UnixNano()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.turns.EnqueueWithOrigin(id, event, "hello", "auto", "", "", nil, origin); err != nil {
			t.Fatal(err)
		}
		if err := store.SetInboxState(event, "queued", id); err != nil {
			t.Fatal(err)
		}
	}
	start := len(sess.Messages())
	batch, err := s.turns.Begin(id, start, func(turns.Turn) bool { return true })
	if err != nil || len(batch) != 2 {
		t.Fatalf("batch=%v err=%v", batch, err)
	}
	cfg := probe.DefaultConfig()
	cfg.Demo = true
	agent, err := probe.New(cfg, sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := probe.Run(t.Context(), agent, time.Second*5, "hello", nil); err != nil {
		t.Fatal(err)
	}
	messages := sess.Messages()
	text := messages[len(messages)-1].Content
	if err := s.turns.Finish(id, batch[0].ID, "completed", text, "", len(messages), nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 33; i++ {
		if _, _, err := s.turns.Enqueue(id, fmt.Sprintf("later-%02d", i), "more", "auto"); err != nil {
			t.Fatal(err)
		}
		later, err := s.turns.Begin(id, len(messages), func(turns.Turn) bool { return false })
		if err != nil || len(later) != 1 {
			t.Fatalf("later batch: %v", err)
		}
		if err := s.turns.Finish(id, later[0].ID, "completed", "ok", "", len(messages), nil); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := q.reconcile(); err != nil {
			t.Fatal(err)
		}
	}
	record, ok, err := store.ClaimPending()
	if err != nil || !ok || !s.deliveryAllowed(store, record) || record.ReplyTo != "m-second-event" || len(store.QueuedInbox()) != 0 || record.Text == "" {
		t.Fatalf("delivery=%+v err=%v", record, err)
	}
	if _, again, _ := store.ClaimPending(); again {
		t.Fatal("merged batch sent twice")
	}
	if _, err := s.identities.Revoke(owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.identities.Bind(ownerPrincipalID, origin.Platform, origin.AccountID, origin.SenderID); err != nil {
		t.Fatal(err)
	}
	if s.deliveryAllowed(store, record) {
		t.Fatal("old reply authorized after rebind")
	}
}
func TestBadReceiptOnlyPausesAffectedGateway(t *testing.T) {
	dir := t.TempDir()
	pages := filepath.Join(dir, "channels", "astrbot", "receipts")
	if err := os.MkdirAll(pages, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pages, "bad.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := probe.DefaultConfig()
	cfg.Demo = true
	s, err := New(Config{Agent: cfg, DataDir: dir, AccessToken: strings.Repeat("a", 40), AstrBot: AstrBotConfig{Enabled: true, Secret: strings.Repeat("b", 40), RoleID: "companion"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	if s.astrbot != nil || s.channelIssues["astrbot"] == "" {
		t.Fatal("gateway was not isolated")
	}
}
