package onebot

import (
	"errors"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/channel"
)

func TestOwnerPrivateTextNormalization(t *testing.T) {
	body := []byte(`{"time":1794067200,"self_id":10001,"post_type":"message","message_type":"private","sub_type":"friend","message_id":"m-7","user_id":20002,"message":[{"type":"text","data":{"text":"  你好  "}}],"sender":{"nickname":"主人"}}`)
	signature := Signature("ingress-secret", body)
	if !VerifySignature("ingress-secret", body, signature) || VerifySignature("wrong", body, signature) || VerifySignature("ingress-secret", append(body, ' '), signature) {
		t.Fatal("HMAC verification did not bind the exact request body")
	}
	now := time.Date(2026, 11, 8, 1, 2, 3, 0, time.UTC)
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002", Now: func() time.Time { return now }}
	envelope, err := Normalize(body, "10001", cfg)
	if err != nil {
		t.Fatal(err)
	}
	wantID, _ := channel.RequestID("10001", "m-7")
	if envelope.EventID != wantID || envelope.Message.Text != "你好" || envelope.Sender.ID != "20002" || envelope.Conversation.Kind != "private" || envelope.PayloadSHA256 != channel.PayloadDigest(body) || !envelope.ReceivedAt.Equal(now) {
		t.Fatalf("unexpected envelope: %#v", envelope)
	}
	again, err := Normalize(body, "10001", cfg)
	if err != nil || again.EventID != envelope.EventID {
		t.Fatal("webhook retry changed deterministic identity")
	}
}

func TestRejectsUntrustedOneBotEvents(t *testing.T) {
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002"}
	guest := []byte(`{"self_id":10001,"post_type":"message","message_type":"private","sub_type":"friend","message_id":8,"user_id":30003,"message":"hi"}`)
	if _, err := Normalize(guest, "10001", cfg); !errors.Is(err, ErrIgnoredEvent) {
		t.Fatalf("guest error = %v", err)
	}
	image := []byte(`{"self_id":10001,"post_type":"message","message_type":"private","sub_type":"friend","message_id":8,"user_id":20002,"message":[{"type":"image","data":{"file":"x"}}]}`)
	if _, err := Normalize(image, "wrong-self", cfg); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("self header error = %v", err)
	}
}

// A picture carries no text of its own. Rejecting it told the model the person had
// said nothing at all; it now arrives as a readable placeholder instead.
func TestImageOnlyMessageBecomesPlaceholder(t *testing.T) {
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002"}
	image := []byte(`{"self_id":10001,"post_type":"message","message_type":"private","sub_type":"friend","message_id":8,"user_id":20002,"message":[{"type":"image","data":{"file":"x","url":"https://example.test/x.png"}}]}`)
	envelope, err := Normalize(image, "10001", cfg)
	if err != nil {
		t.Fatalf("image message rejected: %v", err)
	}
	if !strings.Contains(envelope.Message.Text, "[图片]") {
		t.Fatalf("text = %q, want an image placeholder", envelope.Message.Text)
	}
}

// A sticker and a voice note reach the model as captions, so a turn that was only
// an emoji is still a turn the character can answer.
func TestStickerAndVoiceBecomeCaptions(t *testing.T) {
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002"}
	body := []byte(`{"self_id":10001,"post_type":"message","message_type":"private","sub_type":"friend","message_id":9,"user_id":20002,"message":[{"type":"mface","data":{"summary":"[开心]"}},{"type":"record","data":{"file":"v.amr"}}]}`)
	envelope, err := Normalize(body, "10001", cfg)
	if err != nil {
		t.Fatalf("sticker message rejected: %v", err)
	}
	if !strings.Contains(envelope.Message.Text, "[开心]") || !strings.Contains(envelope.Message.Text, "[语音]") {
		t.Fatalf("text = %q", envelope.Message.Text)
	}
}

// A bot sitting in a group is not a licence to answer there: only listed groups
// are read at all, and inside them the sender is the group member, not the owner.
func TestGroupMessageNeedsAllowList(t *testing.T) {
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002"}
	body := []byte(`{"self_id":10001,"post_type":"message","message_type":"group","group_id":50005,"user_id":30003,"message_id":11,"message":"大家好"}`)
	if _, err := Normalize(body, "10001", cfg); !errors.Is(err, ErrIgnoredEvent) {
		t.Fatalf("unlisted group error = %v", err)
	}
	cfg.GroupIDs = []string{"50005"}
	envelope, err := Normalize(body, "10001", cfg)
	if err != nil {
		t.Fatalf("listed group rejected: %v", err)
	}
	if envelope.Conversation.Kind != "group" || envelope.Conversation.ID != "50005" {
		t.Fatalf("conversation = %+v", envelope.Conversation)
	}
	if envelope.Sender.ID != "30003" {
		t.Fatalf("sender = %q, want the group member rather than the owner", envelope.Sender.ID)
	}
}

// Being addressed is what separates a message meant for the character from one
// meant for the other people in the room.
func TestGroupMessageTracksWhetherTheBotWasAddressed(t *testing.T) {
	cfg := WebhookConfig{AccountID: "10001", OwnerID: "20002", GroupIDs: []string{"50005"}}
	addressed := []byte(`{"self_id":10001,"post_type":"message","message_type":"group","group_id":50005,"user_id":30003,"message_id":12,"message":[{"type":"at","data":{"qq":"10001"}},{"type":"text","data":{"text":" 在吗"}}]}`)
	_, rich, err := NormalizeEvent(addressed, "10001", cfg)
	if err != nil {
		t.Fatalf("addressed group message rejected: %v", err)
	}
	if !rich.Mentioned || rich.Scope != "group" || rich.ChatID != "50005" {
		t.Fatalf("rich = %+v", rich)
	}
	aside := []byte(`{"self_id":10001,"post_type":"message","message_type":"group","group_id":50005,"user_id":30003,"message_id":13,"message":"他们俩在聊什么"}`)
	_, rich, err = NormalizeEvent(aside, "10001", cfg)
	if err != nil {
		t.Fatalf("plain group message rejected: %v", err)
	}
	if rich.Mentioned {
		t.Fatal("a message that does not name the bot must not count as addressed")
	}
}
