package channel

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestFullLedgerArchivesSettledReceiptsWithoutReplaying(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()
	now := time.Now().UTC()
	envelope := Envelope{Version: ContractVersion, EventID: "old-0", Platform: "onebot-v11", Adapter: "test", AccountID: "bot", Conversation: Conversation{Kind: "private", ID: "target"}, Sender: Sender{ID: "target"}, Message: Message{ID: "1", Text: "question"}, ReceivedAt: now, PayloadSHA256: PayloadDigest([]byte("question"))}
	outID := PayloadDigest([]byte("onebot-delivery:chat:old-0:target"))
	for i := range storeLimit {
		request := fmt.Sprintf("old-%d", i)
		id := PayloadDigest([]byte("onebot-delivery:chat:" + request + ":target"))
		store.state.Inbox[request] = InboxRecord{Version: storeVersion, EventID: request, RequestID: request, SessionID: "chat", ExternalID: "1", PayloadSHA256: envelope.PayloadSHA256, State: "completed", ReceivedAt: now, UpdatedAt: now}
		store.state.Outbox[id] = OutboxRecord{Version: storeVersion, DeliveryID: id, SessionID: "chat", RequestID: request, TargetID: "target", ContentSHA256: PayloadDigest([]byte("reply")), State: "sent", CreatedAt: now, UpdatedAt: now}
	}
	queued := store.state.Inbox["old-1"]
	queued.State = "queued"
	store.state.Inbox[queued.EventID] = queued
	unknownID := PayloadDigest([]byte("onebot-delivery:chat:old-2:target"))
	unknown := store.state.Outbox[unknownID]
	unknown.State, unknown.Text = "unknown", "reply"
	store.state.Outbox[unknownID] = unknown
	if err := store.saveLocked(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	next := envelope
	next.EventID, next.Message.ID = "new", "2"
	if _, duplicate, err := store.Accept(next, next.EventID); err != nil || duplicate {
		t.Fatalf("new inbound: duplicate=%v err=%v", duplicate, err)
	}
	if err := store.SetInboxState(next.EventID, "queued", "chat"); err != nil {
		t.Fatal(err)
	}
	if _, duplicate, err := store.SettleCompletion("chat", next.EventID, "target", "new reply", []string{next.EventID}); err != nil || duplicate {
		t.Fatalf("new delivery: duplicate=%v err=%v", duplicate, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if record, duplicate, err := store.Accept(envelope, envelope.EventID); err != nil || !duplicate || record.State != "completed" {
		t.Fatalf("old inbound: record=%+v duplicate=%v err=%v", record, duplicate, err)
	}
	if record, ok := store.InboxForRequest("chat", envelope.EventID); !ok || record.ExternalID != "1" {
		t.Fatalf("lost channel origin: record=%+v found=%v", record, ok)
	}
	if record, duplicate, err := store.CreateOutbox("chat", envelope.EventID, "target", "reply"); err != nil || !duplicate || record.DeliveryID != outID || record.State != "sent" {
		t.Fatalf("old delivery: record=%+v duplicate=%v err=%v", record, duplicate, err)
	}
	if _, _, err := store.CreateOutbox("chat", envelope.EventID, "target", "changed"); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed delivery should conflict: %v", err)
	}
	if items := store.QueuedInbox(); len(items) != 1 || items[0].EventID != queued.EventID {
		t.Fatalf("queued inbox after archive: %+v", items)
	}
	if record, ok, err := store.ClaimPending(); err != nil || !ok || record.RequestID != next.EventID {
		t.Fatalf("claim new delivery: record=%+v found=%v err=%v", record, ok, err)
	}
	if _, ok, err := store.ClaimPending(); err != nil || ok {
		t.Fatalf("older delivery was replayed: found=%v err=%v", ok, err)
	}
	if stats := store.Stats(); stats.Inbox["completed"] != storeLimit || stats.Outbox["sent"] != storeLimit-1 || stats.Outbox["unknown"] != 1 {
		t.Fatalf("settled and unknown receipts after archive: %+v", stats)
	}
}

func TestStoreDedupesAndDoesNotReplayUncertainDelivery(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	envelope := Envelope{Version: ContractVersion, EventID: "event-one", Platform: "onebot-v11", Adapter: "test", AccountID: "10001", Conversation: Conversation{Kind: "private", ID: "20002"}, Sender: Sender{ID: "20002"}, Message: Message{ID: "7", Text: "hello"}, OccurredAt: now, ReceivedAt: now, PayloadSHA256: PayloadDigest([]byte("one"))}
	if _, duplicate, err := store.Accept(envelope, "event-one"); err != nil || duplicate {
		t.Fatalf("accept duplicate=%v err=%v", duplicate, err)
	}
	if _, duplicate, err := store.Accept(envelope, "event-one"); err != nil || !duplicate {
		t.Fatalf("retry duplicate=%v err=%v", duplicate, err)
	}
	conflict := envelope
	conflict.PayloadSHA256 = PayloadDigest([]byte("different"))
	if _, _, err := store.Accept(conflict, "event-one"); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict error = %v", err)
	}
	key := ConversationKey{Platform: "onebot-v11", AccountID: "10001", ConversationKind: "private", ConversationID: "20002", RoleID: "companion"}
	mapping, created, err := store.ProvisionMapping(key, "channel-session")
	if err != nil || !created || mapping.State != "provisioning" {
		t.Fatalf("mapping=%#v created=%v err=%v", mapping, created, err)
	}
	if err := store.ActivateMapping(key, mapping.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetInboxState(envelope.EventID, "queued", mapping.SessionID); err != nil {
		t.Fatal(err)
	}
	outbox, duplicate, err := store.SettleCompletion(mapping.SessionID, envelope.EventID, "20002", "reply", []string{envelope.EventID})
	if err != nil || duplicate || outbox.State != "pending" {
		t.Fatalf("outbox=%#v duplicate=%v err=%v", outbox, duplicate, err)
	}
	claimed, ok, err := store.ClaimPending()
	if err != nil || !ok || claimed.State != "sending" {
		t.Fatalf("claim=%#v ok=%v err=%v", claimed, ok, err)
	}
	if err := store.RecordProgress(claimed.DeliveryID, 1, 3); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordProgress(claimed.DeliveryID, 0, 3); err == nil {
		t.Fatal("confirmed segment count went backwards")
	}
	attention := envelope
	attention.EventID = "event-two"
	attention.Message.ID = "8"
	attention.PayloadSHA256 = PayloadDigest([]byte("two"))
	if _, _, err := store.Accept(attention, attention.EventID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if _, ok, err := reopened.ClaimPending(); err != nil || ok {
		t.Fatalf("uncertain delivery was replayable: ok=%v err=%v", ok, err)
	}
	reopened.mu.Lock()
	record := reopened.state.Outbox[claimed.DeliveryID]
	if record.Confirmed != 1 || record.Planned != 3 {
		t.Error("lost partial delivery receipt on restart")
	}
	state := record.State
	inboxState := reopened.state.Inbox[envelope.EventID].State
	attentionState := reopened.state.Inbox[attention.EventID].State
	reopened.mu.Unlock()
	if state != "unknown" || inboxState != "completed" || attentionState != "needs_attention" {
		t.Fatalf("restart state outbox=%s inbox=%s accepted=%s", state, inboxState, attentionState)
	}
	for range 2 {
		if err := reopened.AcknowledgeDelivery(claimed.DeliveryID, "sent"); err != nil {
			t.Fatalf("late or duplicate acknowledgment failed: %v", err)
		}
	}
	if _, ok, err := reopened.ClaimPending(); err != nil || ok {
		t.Fatalf("settled delivery was requeued: ok=%v err=%v", ok, err)
	}
}

func TestStoreStatusAndRevocationStopPendingPrivateDelivery(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	intent := DeliveryIntent{Platform: "aiocqhttp", AccountID: "bot-1", ConversationKind: "private", SessionID: "session-one", RequestID: "request-one", TargetID: "friend-one", Text: "reply"}
	record, _, err := store.CreateDelivery(intent)
	if err != nil {
		t.Fatal(err)
	}
	stats := store.Stats()
	if stats.Outbox["pending"] != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if err := store.FailPrivateDeliveries("aiocqhttp", "bot-1"); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	failed := store.state.Outbox[record.DeliveryID]
	store.mu.Unlock()
	if failed.State != "failed" || failed.Text != "" || store.Stats().Outbox["failed"] != 1 {
		t.Fatalf("delivery after revoke = %+v", failed)
	}
}

// Reaching needs_attention from queued is a valid transition, and queued drops the
// envelope. Reopening such a store used to reject the file it had just written:
// the running process held the state in memory, so the damage only appeared on the
// next restart, as a service that would not start at all.
func TestStoreReopensAttentionRecordWithoutEnvelope(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	envelope := Envelope{Version: ContractVersion, EventID: "event-attention", Platform: "onebot-v11", Adapter: "test", AccountID: "10001", Conversation: Conversation{Kind: "private", ID: "20002"}, Sender: Sender{ID: "20002"}, Message: Message{ID: "9", Text: "late"}, OccurredAt: now, ReceivedAt: now, PayloadSHA256: PayloadDigest([]byte("late"))}
	if _, _, err := store.Accept(envelope, envelope.EventID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetInboxState(envelope.EventID, "queued", ""); err != nil {
		t.Fatal(err)
	}
	if err := store.SetInboxState(envelope.EventID, "needs_attention", ""); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	written := store.state.Inbox[envelope.EventID]
	store.mu.Unlock()
	if written.State != "needs_attention" || written.Envelope != nil {
		t.Fatalf("expected needs_attention without envelope, got state=%q envelope=%v", written.State, written.Envelope != nil)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopening a store it wrote itself failed: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	if state := reopened.Stats().Inbox["needs_attention"]; state != 1 {
		t.Fatalf("needs_attention count = %d", state)
	}
}
