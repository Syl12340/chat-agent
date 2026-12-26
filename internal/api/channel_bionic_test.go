package api

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/channel/onebot"
	"chat-agent/internal/companion"
)

// recordingSender stands in for the OneBot HTTP provider so pacing can be checked
// without a QQ implementation running behind a loopback port.
type recordingSender struct {
	mu           sync.Mutex
	messages     []string
	pokes        []string
	images       []string
	conversation string
	failAt       int
	sent         int
}

func (r *recordingSender) SendText(_ context.Context, conversation, _, text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent++
	if r.failAt > 0 && r.sent == r.failAt {
		return onebot.ErrActionRejected
	}
	r.messages = append(r.messages, text)
	r.conversation = conversation
	return nil
}

func (r *recordingSender) SendPoke(_ context.Context, conversation, chatID, targetID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pokes = append(r.pokes, conversation+":"+chatID+"->"+targetID)
	return nil
}

func (r *recordingSender) SendImageFile(_ context.Context, _, _, path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.images = append(r.images, path)
	return nil
}

func (r *recordingSender) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.messages...)
}

func newPacingTestIntegration(sender bubbleSender) *oneBotIntegration {
	return &oneBotIntegration{
		client:      sender,
		config:      OneBotConfig{AccountID: "10001"},
		ctx:         context.Background(),
		jitter:      nil,
		waitFor:     func(context.Context, time.Duration) bool { return true },
		lastArrival: map[string]time.Time{},
		repliedAt:   map[string]time.Time{},
	}
}

func outboxRecord(text string) channelstore.OutboxRecord {
	return channelstore.OutboxRecord{
		DeliveryID:   "delivery-1",
		SessionID:    "session-1",
		Conversation: "private",
		TargetID:     "20002",
		Text:         text,
		State:        "pending",
		CreatedAt:    time.Now().Add(-time.Minute),
	}
}

// Three bubbles worth of reply, split explicitly so the test does not depend on
// where the sentence splitter happens to cut.
const threeBubbleReply = "第一句在这里说完[split]第二句也在这里说完[split]第三句还是在这里说完"

// A long answer is meant to reach the chat as several short bubbles, not one wall.
func TestDeliverSendsEachBubbleInOrder(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	reply := "我今天下午去图书馆借了两本书，一本讲分布式系统，另一本讲编译原理，还有一本顺手拿的散文集。回来路上买了杯奶茶，结果忘了拿吸管，只好又折回去要了一根。晚上打算先把分布式那本翻一翻，看能不能想明白之前那个一致性问题。"

	if state := integration.deliver(outboxRecord(reply)); state != "sent" {
		t.Fatalf("state = %q, want sent", state)
	}
	messages := sender.snapshot()
	if len(messages) < 2 {
		t.Fatalf("sent %d bubble(s), want a split reply: %v", len(messages), messages)
	}
	if len(messages) > 3 {
		t.Fatalf("sent %d bubbles, more than the limit: %v", len(messages), messages)
	}
	for _, message := range messages {
		if len([]rune(message)) > 70 {
			t.Errorf("bubble of %d runes is too long to read as typing: %q", len([]rune(message)), message)
		}
	}
}

// Short replies must not be split into stutter.
func TestDeliverKeepsShortReplyInOneBubble(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	if state := integration.deliver(outboxRecord("在的，怎么了？")); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if messages := sender.snapshot(); len(messages) != 1 {
		t.Fatalf("sent %v, want exactly one bubble", messages)
	}
}

// The person writing again before the first bubble voids the reply: nothing is
// sent instead of starting to talk over them. (A mid-reply arrival still ends
// after the first bubble; see the QQ delivery check.)
func TestDeliverStopsWhenPersonWritesAgain(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord(threeBubbleReply)
	// The person spoke after this reply was created, but before it finished.
	integration.markArrival(record.SessionID)

	if state := integration.deliver(record); state != "failed" {
		t.Fatalf("state = %q, want failed for a reply voided before its first bubble", state)
	}
	if messages := sender.snapshot(); len(messages) != 0 {
		t.Fatalf("sent %d bubble(s), want none for a superseded reply: %v", len(messages), messages)
	}
}

// A reply that was already finished before the person spoke is not interrupted.
func TestDeliverIgnoresEarlierArrivals(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord(threeBubbleReply)
	// The arrival happened before the outbox record was created, so it belongs to
	// an earlier exchange.
	integration.arrivalMu.Lock()
	integration.lastArrival[record.SessionID] = record.CreatedAt.Add(-time.Second)
	integration.arrivalMu.Unlock()

	if state := integration.deliver(record); state != "sent" {
		t.Fatalf("state = %q, want sent", state)
	}
	if messages := sender.snapshot(); len(messages) != 3 {
		t.Fatalf("sent %d bubble(s), want all three: %v", len(messages), messages)
	}
}

// A rejected later bubble means the reply is partly delivered, which only
// "unknown" describes honestly.
func TestDeliverSettlesPartialFailureAsUnknown(t *testing.T) {
	sender := &recordingSender{failAt: 2}
	integration := newPacingTestIntegration(sender)
	if state := integration.deliver(outboxRecord(threeBubbleReply)); state != "unknown" {
		t.Fatalf("state = %q, want unknown", state)
	}
}

func TestDeliverSettlesFirstBubbleFailureAsFailed(t *testing.T) {
	sender := &recordingSender{failAt: 1}
	integration := newPacingTestIntegration(sender)
	if state := integration.deliver(outboxRecord("在的，怎么了？")); state != "failed" {
		t.Fatalf("state = %q, want failed", state)
	}
}

// The group endpoint is a different OneBot action; sending a group reply through
// the private call used to reach the wrong conversation and report success.
func TestDeliverPassesConversationKind(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord("在的，怎么了？")
	record.Conversation = "group"
	if state := integration.deliver(record); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if sender.conversation != "group" {
		t.Fatalf("conversation = %q, want group", sender.conversation)
	}
}

func TestDeliverStopsWhenContextCanceled(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	integration.ctx = ctx
	integration.waitFor = nil // real timer path, so cancellation is what stops it
	start := time.Now()
	if state := integration.deliver(outboxRecord(threeBubbleReply)); state != "unknown" {
		t.Fatalf("state = %q, want unknown", state)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("cancelled reply waited %v", elapsed)
	}
}

func TestSupersededComparesArrivalWithDeliveryCreation(t *testing.T) {
	integration := newPacingTestIntegration(&recordingSender{})
	record := outboxRecord("x")
	if integration.superseded(record) {
		t.Fatal("no arrival recorded, so nothing superseded the reply")
	}
	integration.markArrival(record.SessionID)
	if !integration.superseded(record) {
		t.Fatal("an arrival after the record was created should supersede it")
	}
	integration.markArrival("")
	if len(integration.lastArrival) != 1 {
		t.Fatalf("empty session id must not be recorded: %v", integration.lastArrival)
	}
}

// A poke action travels beside the words instead of being dropped.
func TestDeliverSendsPokeAction(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord("戳你一下[poke]")
	if state := integration.deliver(record); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if len(sender.pokes) != 1 {
		t.Fatalf("pokes = %v, want exactly one", sender.pokes)
	}
	// In a direct message the only person available to poke is the other side.
	if sender.pokes[0] != "private:20002->20002" {
		t.Fatalf("poke = %q", sender.pokes[0])
	}
}

// A deployment without a decision model has no scorer, so the gate keeps its
// rules-only behaviour instead of calling something that does not exist.
func TestAttentionScorerNeedsDecisionModel(t *testing.T) {
	if scorer := newDecisionAttentionScorer(nil, "companion"); scorer != nil {
		t.Fatal("no decision model means no scorer")
	}
}

// The cooldown that keeps the character from answering a group twice in a row is
// tracked per chat.
func TestReplyCooldownTracksChats(t *testing.T) {
	integration := newPacingTestIntegration(&recordingSender{})
	if integration.inCooldown("50005") {
		t.Fatal("nothing has been said yet")
	}
	integration.markReplied("50005")
	if !integration.inCooldown("50005") {
		t.Fatal("just spoke, so this chat should be cooling down")
	}
	if integration.inCooldown("60006") {
		t.Fatal("the cooldown belongs to one chat, not to the channel")
	}
	integration.markReplied("")
	if _, ok := integration.repliedAt[""]; ok {
		t.Fatal("an empty chat id must not be recorded")
	}
}

// A sticker action resolves through the vault and goes out as an image.
func TestDeliverSendsStickerFromVault(t *testing.T) {
	dir := t.TempDir()
	stickerDir := filepath.Join(dir, "stickers")
	if err := os.MkdirAll(stickerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stickerDir, "happy.png"), []byte("PNG"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := `{"version":1,"stickers":[{"id":"happy","file":"happy.png","tags":["开心"]}]}`
	if err := os.WriteFile(filepath.Join(stickerDir, "index.json"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	vault, err := companion.OpenStickerVault(stickerDir)
	if err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	integration.stickers = vault
	if state := integration.deliver(outboxRecord("抱抱[sticker:开心]")); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if len(sender.images) != 1 || filepath.Base(sender.images[0]) != "happy.png" {
		t.Fatalf("images = %v", sender.images)
	}
}

// A tag with no picture behind it sends nothing rather than a wrong sticker.
func TestDeliverSkipsStickerWithoutTag(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	if state := integration.deliver(outboxRecord("抱抱[sticker:不存在的表情]")); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if len(sender.images) != 0 {
		t.Fatalf("images = %v, want none", sender.images)
	}
}

// In a group the runtime cannot know who the character meant, so it does not poke.
func TestDeliverSkipsPokeWithoutTargetInGroup(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord("戳你一下[poke]")
	record.Conversation = "group"
	record.TargetID = "50005"
	if state := integration.deliver(record); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if len(sender.pokes) != 0 {
		t.Fatalf("group poke without a target must be skipped, got %v", sender.pokes)
	}
}

// Switching off the multi-bubble rhythm must actually change how the reply is sent,
// not just how it is described in settings.
func TestDeliverHonoursPerChatRhythm(t *testing.T) {
	settings, err := channelstore.OpenBionicSettings(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	record := outboxRecord(threeBubbleReply)

	split := &recordingSender{}
	splitIntegration := newPacingTestIntegration(split)
	splitIntegration.bionic = settings
	if state := splitIntegration.deliver(record); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if got := len(split.snapshot()); got != 3 {
		t.Fatalf("default rhythm sent %d bubbles, want 3", got)
	}

	scope := channelstore.BionicScope{
		Platform: "onebot-v11", AccountID: "10001",
		ConversationKind: record.Conversation, ConversationID: record.TargetID,
	}
	features := settings.Get(scope)
	features.ChunkPacing = false
	if err := settings.Set(scope, features); err != nil {
		t.Fatal(err)
	}

	single := &recordingSender{}
	singleIntegration := newPacingTestIntegration(single)
	singleIntegration.bionic = settings
	if state := singleIntegration.deliver(record); state != "sent" {
		t.Fatalf("state = %q", state)
	}
	if got := len(single.snapshot()); got != 1 {
		t.Fatalf("rhythm switched off sent %d bubbles, want 1: %v", got, single.snapshot())
	}
}

func TestArrivalDuringBubbleDelay(t *testing.T) {
	sender := &recordingSender{}
	integration := newPacingTestIntegration(sender)
	record := outboxRecord(threeBubbleReply)
	integration.waitFor = func(context.Context, time.Duration) bool { integration.markArrival(record.SessionID); return true }
	if state := integration.deliver(record); state != "unknown" || len(sender.snapshot()) != 1 {
		t.Fatalf("state=%s sent=%v", state, sender.snapshot())
	}
}
