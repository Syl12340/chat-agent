// Package onebot implements the narrow OneBot v11 protocol boundary used by
// chat-agent. SnowLuma is one compatible external implementation; its runtime
// and source code are not embedded here.
package onebot

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"chat-agent/internal/channel"
)

var (
	ErrInvalidSignature = errors.New("invalid onebot signature")
	ErrInvalidEvent     = errors.New("invalid onebot event")
	ErrIgnoredEvent     = errors.New("onebot event is outside the configured owner private channel")
	ErrUnsupported      = errors.New("unsupported onebot message")
)

type WebhookConfig struct {
	AccountID string
	OwnerID   string
	Adapter   string
	// GroupIDs are the groups this deployment agreed to speak in. Being added to a
	// group is not consent for a bot to talk there, so groups are opt-in and an
	// unlisted one is ignored exactly like an unlisted sender.
	GroupIDs []string
	Now      func() time.Time
}

// HasGroup reports whether a group is on the allow list.
func (c WebhookConfig) HasGroup(groupID string) bool {
	for _, allowed := range c.GroupIDs {
		if allowed != "" && allowed == groupID {
			return true
		}
	}
	return false
}

type id string

func (v *id) UnmarshalJSON(data []byte) error {
	var text string
	if len(data) > 0 && data[0] == '"' {
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
	} else {
		var number json.Number
		if err := json.Unmarshal(data, &number); err != nil {
			return err
		}
		text = number.String()
	}
	if text == "" {
		return ErrInvalidEvent
	}
	*v = id(text)
	return nil
}

type event struct {
	Time        int64           `json:"time"`
	SelfID      id              `json:"self_id"`
	PostType    string          `json:"post_type"`
	MessageType string          `json:"message_type"`
	SubType     string          `json:"sub_type"`
	GroupID     id              `json:"group_id"`
	MessageID   id              `json:"message_id"`
	UserID      id              `json:"user_id"`
	Message     json.RawMessage `json:"message"`
	Sender      struct {
		Nickname string `json:"nickname"`
		Card     string `json:"card"`
	} `json:"sender"`
}

// VerifySignature authenticates the exact bytes received on the wire. The
// sha1= prefix and HMAC behavior match the OneBot HTTP POST adapter contract.
func VerifySignature(secret string, body []byte, signature string) bool {
	if secret == "" || !strings.HasPrefix(signature, "sha1=") {
		return false
	}
	want, err := hex.DecodeString(strings.TrimPrefix(signature, "sha1="))
	if err != nil || len(want) != sha1.Size {
		return false
	}
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write(body)
	return hmac.Equal(mac.Sum(nil), want)
}

func Signature(secret string, body []byte) string {
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha1=" + hex.EncodeToString(mac.Sum(nil))
}

func Normalize(body []byte, selfHeader string, cfg WebhookConfig) (channel.Envelope, error) {
	envelope, _, err := NormalizeEvent(body, selfHeader, cfg)
	return envelope, err
}

// NormalizeEvent is Normalize plus the rich view of the message. A caller deciding
// whether a group message deserves an answer needs to know the bot was addressed,
// and that cannot live on the envelope: the envelope is the on-disk channel
// contract and must not grow a field for a runtime decision.
func NormalizeEvent(body []byte, selfHeader string, cfg WebhookConfig) (channel.Envelope, channel.RichMessage, error) {
	if len(body) == 0 || len(body) > 256<<10 || strings.TrimSpace(cfg.AccountID) == "" || strings.TrimSpace(cfg.OwnerID) == "" || selfHeader != cfg.AccountID {
		return channel.Envelope{}, channel.RichMessage{}, ErrInvalidEvent
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var incoming event
	if err := decoder.Decode(&incoming); err != nil {
		return channel.Envelope{}, channel.RichMessage{}, fmt.Errorf("%w: %v", ErrInvalidEvent, err)
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return channel.Envelope{}, channel.RichMessage{}, ErrInvalidEvent
	}
	accountID := string(incoming.SelfID)
	if incoming.PostType != "message" || accountID != cfg.AccountID {
		return channel.Envelope{}, channel.RichMessage{}, ErrIgnoredEvent
	}
	conversationKind, chatID, senderID := "private", cfg.OwnerID, cfg.OwnerID
	switch incoming.MessageType {
	case "private":
		if incoming.SubType != "friend" || string(incoming.UserID) != cfg.OwnerID || cfg.OwnerID == accountID {
			return channel.Envelope{}, channel.RichMessage{}, ErrIgnoredEvent
		}
	case "group":
		groupID := string(incoming.GroupID)
		if groupID == "" || !cfg.HasGroup(groupID) {
			return channel.Envelope{}, channel.RichMessage{}, ErrIgnoredEvent
		}
		conversationKind, chatID = "group", groupID
		senderID = string(incoming.UserID)
		if senderID == "" || senderID == accountID {
			return channel.Envelope{}, channel.RichMessage{}, ErrIgnoredEvent
		}
	default:
		return channel.Envelope{}, channel.RichMessage{}, ErrIgnoredEvent
	}
	messageID := string(incoming.MessageID)
	if messageID == "" {
		return channel.Envelope{}, channel.RichMessage{}, ErrInvalidEvent
	}
	// Read the whole message, not just its text: a picture or a sticker used to
	// vanish here, so the model was told a person said nothing at all.
	segments, err := channel.ParseOneBotSegments(incoming.Message)
	if err != nil {
		// A message this adapter cannot read is unsupported, not malformed: the
		// provider is told to stop sending it rather than that its request was bad.
		return channel.Envelope{}, channel.RichMessage{}, ErrUnsupported
	}
	rich := channel.RichMessage{
		Channel:   "onebot_v11",
		Scope:     conversationKind,
		ChatID:    chatID,
		SenderID:  senderID,
		MessageID: messageID,
		Segments:  segments,
	}
	// In a group, being addressed is what separates a message meant for the
	// character from one meant for the other people in the room.
	if conversationKind == "group" {
		rich.Mentioned = rich.AddressedTo(accountID)
	}
	text := rich.Text()
	if text == "" {
		return channel.Envelope{}, channel.RichMessage{}, ErrInvalidEvent
	}
	requestID, err := channel.RequestID(accountID, messageID)
	if err != nil {
		return channel.Envelope{}, channel.RichMessage{}, err
	}
	now := time.Now().UTC()
	if cfg.Now != nil {
		now = cfg.Now().UTC()
	}
	occurredAt := now
	if incoming.Time > 0 {
		occurredAt = time.Unix(incoming.Time, 0).UTC()
	}
	displayName := strings.TrimSpace(incoming.Sender.Card)
	if displayName == "" {
		displayName = strings.TrimSpace(incoming.Sender.Nickname)
	}
	rich.SenderName = displayName
	rich.Timestamp = occurredAt.Unix()
	adapter := strings.TrimSpace(cfg.Adapter)
	if adapter == "" {
		adapter = "onebot-http-post"
	}
	envelope := channel.Envelope{
		Version:       channel.ContractVersion,
		EventID:       requestID,
		Platform:      "onebot-v11",
		Adapter:       adapter,
		AccountID:     accountID,
		Conversation:  channel.Conversation{Kind: conversationKind, ID: chatID},
		Sender:        channel.Sender{ID: senderID, DisplayName: displayName},
		Message:       channel.Message{ID: messageID, Text: text},
		OccurredAt:    occurredAt,
		ReceivedAt:    now,
		PayloadSHA256: channel.PayloadDigest(body),
	}
	if err := envelope.Validate(); err != nil {
		return channel.Envelope{}, channel.RichMessage{}, err
	}
	return envelope, rich, nil
}

func decimalID(value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0, ErrInvalidEvent
	}
	return n, nil
}
