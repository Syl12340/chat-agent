package turns

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/probe"
)

func TestConsecutiveLongRepliesSettle(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for i := range 4 {
		id := fmt.Sprintf("turn-%d", i)
		if _, _, err := store.Enqueue("chat", id, "long reply", "auto"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Begin("chat", i, nil); err != nil {
			t.Fatal(err)
		}
		if err := store.Finish("chat", id, "completed", strings.Repeat("a", 4<<20), "", i+1, nil); err != nil {
			t.Fatalf("settle %s: %v", id, err)
		}
	}
	items, paused, err := store.List("chat")
	if err != nil || paused || len(items) != 4 || len(items[3].Text) != 4<<20 || items[0].Status != "completed" {
		t.Fatalf("unexpected ledger after long replies: count=%d paused=%v err=%v", len(items), paused, err)
	}
}

func TestArchiveUnblocksFullLedgerAndKeepsReceipts(t *testing.T) {
	const id = "long-session"
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	initial := &state{Version: 6, SessionID: id}
	for i := range 2048 {
		initial.Items = append(initial.Items, record{
			Turn: Turn{ID: fmt.Sprintf("request-%d", i), Sequence: i + 1, Status: "completed",
				Content: "question", Mode: "auto", CreatedAt: now, Stats: TurnStats{Steps: 1, Usage: probe.Usage{OutputTokens: 1}}},
			Digest: optionsDigest("question", "auto", "", "", nil, TurnOrigin{}),
		})
	}
	if err := store.save(initial); err != nil {
		t.Fatal(err)
	}
	if _, duplicate, err := store.Enqueue(id, "new", "continue", "auto"); err != nil || duplicate {
		t.Fatalf("enqueue after 2048 settled requests: duplicate=%v err=%v", duplicate, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if turn, err := store.FindSubmission(id, "request-0", "question", "auto", "", "", nil, TurnOrigin{}); err != nil || turn.Status != "completed" {
		t.Fatalf("read-only lookup after archive: turn=%+v err=%v", turn, err)
	}
	if turn, duplicate, err := store.Enqueue(id, "request-0", "question", "auto"); err != nil || !duplicate || turn.Status != "completed" {
		t.Fatalf("retry after restart: turn=%+v duplicate=%v err=%v", turn, duplicate, err)
	}
	if _, _, err := store.Enqueue(id, "request-0", "different question", "auto"); !errors.Is(err, ErrConflict) {
		t.Fatalf("archived request was reused with different content: %v", err)
	}
	usage, err := store.UsageSince(id, now.Add(-time.Hour))
	if err != nil || len(usage) != len(initial.Items) {
		t.Fatalf("usage across archive: count=%d err=%v", len(usage), err)
	}
}
