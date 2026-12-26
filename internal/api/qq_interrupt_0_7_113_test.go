package api

import (
	"context"
	"testing"
	"time"

	"chat-agent/internal/channel"
)

func qqInterruptFixture(t *testing.T) (*Server, *qqOfficialIntegration, *channel.Store, []string) {
	t.Helper()
	s := qqTestServer(t)
	identity, bound := s.identities.Resolve("qq-official", "bot", "owner-openid")
	if !bound {
		t.Fatal("no fixture binding")
	}
	store, err := channel.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	key := channel.ConversationKey{Platform: "qq-official", AccountID: "bot", ConversationKind: "private", ConversationID: "owner-openid", RoleID: "companion"}
	if _, _, err := store.ProvisionMapping(key, "linked_session"); err != nil {
		t.Fatal(err)
	}
	if err := store.ActivateMapping(key, "linked_session"); err != nil {
		t.Fatal(err)
	}
	q := &qqOfficialIntegration{server: s, store: store, wake: make(chan struct{}, 1)}
	ids := []string{"first", "second"}
	for _, id := range ids {
		ev := qqEnvelope(id, id, id)
		if _, _, err := store.AcceptBound(ev, id, identity.VerifiedAt.UnixNano()); err != nil {
			t.Fatal(err)
		}
		if err := store.SetInboxState(id, "queued", "linked_session"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Millisecond)
	}
	return s, q, store, ids
}

// A merged batch must answer the latest message it actually consumed. It used
// to quote the first request id, so the reply pointed at an older message.
func TestQQBatchRepliesToTheLatestConsumedMessage(t *testing.T) {
	s, q, store, ids := qqInterruptFixture(t)
	if err := q.TurnCompleted(context.Background(), TurnCompletion{SessionID: "linked_session", RequestID: "first", RequestIDs: ids, Text: "old reply"}); err != nil {
		t.Fatal(err)
	}
	rec, ok, err := store.ClaimPending()
	if err != nil || !ok {
		t.Fatalf("batch reply was not deliverable: ok=%v err=%v", ok, err)
	}
	if rec.ReplyTo != "m-second" {
		t.Fatalf("reply_to = %q, want the latest consumed inbound m-second", rec.ReplyTo)
	}
	if store.Interrupted(rec) {
		t.Fatal("the latest message was treated as an interruption")
	}
	if !s.deliveryAllowed(store, rec) {
		t.Fatal("the merged batch reply passed the interruption check but not the identity gate")
	}
}

// Settling only the first message while a second one has already arrived must
// invalidate the old answer: the person has moved on.
func TestQQNewInboundCancelsReplyForEarlierMessage(t *testing.T) {
	_, q, store, _ := qqInterruptFixture(t)
	if err := q.TurnCompleted(context.Background(), TurnCompletion{SessionID: "linked_session", RequestID: "first", RequestIDs: []string{"first"}, Text: "old reply"}); err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := store.ClaimPending(); err != nil || ok {
		t.Fatalf("stale reply for the earlier message was claimable: ok=%v err=%v rec=%+v", ok, err, rec)
	}
}
