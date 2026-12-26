package onebot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

var ErrActionRejected = errors.New("onebot action rejected")

type ActionConfig struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

type ActionClient struct {
	base  string
	token string
	http  *http.Client
}

func NewActionClient(cfg ActionConfig) (*ActionClient, error) {
	parsed, err := url.Parse(cfg.BaseURL)
	if err != nil || parsed.Scheme != "http" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || !loopbackHost(parsed.Hostname()) {
		return nil, errors.New("onebot action URL must be loopback HTTP")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("onebot action token is required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	client := &http.Client{
		Timeout: cfg.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &ActionClient{base: strings.TrimRight(parsed.String(), "/"), token: cfg.Token, http: client}, nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// call posts one OneBot action and treats the provider's own status field as the
// verdict. Providers report failures inside a 200 response, so the status code
// alone would call a rejected message delivered.
func (c *ActionClient) call(ctx context.Context, endpoint string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var result struct {
		Status  string `json:"status"`
		Retcode int    `json:"retcode"`
		Wording string `json:"wording"`
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if err := decoder.Decode(&result); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || result.Retcode != 0 || result.Status == "failed" {
		return fmt.Errorf("%w: HTTP %d retcode %d", ErrActionRejected, resp.StatusCode, result.Retcode)
	}
	return nil
}

// messageTarget resolves the endpoint and id field for a conversation.
func messageTarget(conversation, targetID string) (endpoint, idField string, target int64, err error) {
	target, err = decimalID(targetID)
	if err != nil {
		return "", "", 0, err
	}
	switch conversation {
	case "private", "":
		return "/send_private_msg", "user_id", target, nil
	case "group":
		return "/send_group_msg", "group_id", target, nil
	}
	return "", "", 0, ErrInvalidEvent
}

func textSegment(text string) map[string]any {
	return map[string]any{"type": "text", "data": map[string]string{"text": text}}
}

// SendText delivers one text bubble to a private chat or a group. The caller names
// the kind: pushing a group message through the private endpoint reaches the wrong
// conversation and still reports success, so the kind is required, not defaulted.
func (c *ActionClient) SendText(ctx context.Context, conversation, targetID, text string) error {
	return c.sendText(ctx, conversation, targetID, "", "", text)
}

func (c *ActionClient) SendGroupReply(ctx context.Context, groupID, messageID, senderID, text string) error {
	return c.sendText(ctx, "group", groupID, messageID, senderID, text)
}

func (c *ActionClient) sendText(ctx context.Context, conversation, targetID, replyTo, mentionID, text string) error {
	if strings.TrimSpace(text) == "" || len(text) > 64<<10 {
		return ErrInvalidEvent
	}
	endpoint, idField, target, err := messageTarget(conversation, targetID)
	if err != nil {
		return err
	}
	segments := make([]map[string]any, 0, 3)
	if conversation == "group" {
		if _, err := decimalID(replyTo); err == nil {
			segments = append(segments, map[string]any{"type": "reply", "data": map[string]string{"id": replyTo}})
		}
		if _, err := decimalID(mentionID); err == nil {
			segments = append(segments, map[string]any{"type": "at", "data": map[string]string{"qq": mentionID}})
		}
	}
	segments = append(segments, textSegment(text))
	return c.call(ctx, endpoint, map[string]any{
		idField:   target,
		"message": segments,
	})
}

// SendImage delivers a picture. The provider is given the URL rather than bytes:
// OneBot implementations fetch it themselves, and streaming image bytes through
// this process would make every send as slow as the file is large.
func (c *ActionClient) SendImage(ctx context.Context, conversation, targetID, imageURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(imageURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ErrInvalidEvent
	}
	endpoint, idField, target, err := messageTarget(conversation, targetID)
	if err != nil {
		return err
	}
	return c.call(ctx, endpoint, map[string]any{
		idField: target,
		"message": []map[string]any{
			{"type": "image", "data": map[string]string{"file": parsed.String()}},
		},
	})
}

// SendImageFile delivers an image that already exists on this machine. The path must
// be absolute and must have been resolved from a validated store: this method only
// refuses relative paths, because a relative one would be resolved against whatever
// the provider's working directory happens to be.
func (c *ActionClient) SendImageFile(ctx context.Context, conversation, targetID, path string) error {
	if !filepath.IsAbs(path) {
		return ErrInvalidEvent
	}
	endpoint, idField, target, err := messageTarget(conversation, targetID)
	if err != nil {
		return err
	}
	file := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	return c.call(ctx, endpoint, map[string]any{
		idField: target,
		"message": []map[string]any{
			{"type": "image", "data": map[string]string{"file": file}},
		},
	})
}

// SendVoiceFile delivers a short voice note that already exists on this machine.
// Like SendImageFile it requires an absolute path and hands the provider a file
// URL rather than streaming the audio bytes through this process.
func (c *ActionClient) SendVoiceFile(ctx context.Context, conversation, targetID, path string) error {
	if !filepath.IsAbs(path) {
		return ErrInvalidEvent
	}
	endpoint, idField, target, err := messageTarget(conversation, targetID)
	if err != nil {
		return err
	}
	file := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String()
	return c.call(ctx, endpoint, map[string]any{
		idField: target,
		"message": []map[string]any{
			{"type": "record", "data": map[string]string{"file": file}},
		},
	})
}

// SendPoke pokes someone. In a group the person and the group are both needed: the
// group says where, the person says who. Poking whoever happened to speak last is
// not something this method is allowed to guess.
func (c *ActionClient) SendPoke(ctx context.Context, conversation, chatID, targetID string) error {
	target, err := decimalID(targetID)
	if err != nil {
		return err
	}
	payload := map[string]any{"user_id": target}
	if conversation == "group" {
		group, groupErr := decimalID(chatID)
		if groupErr != nil {
			return groupErr
		}
		payload["group_id"] = group
	}
	return c.call(ctx, "/send_poke", payload)
}

// SendEmojiLike puts a reaction on a message instead of answering it, which is the
// cheapest way for a character to show it was listening.
func (c *ActionClient) SendEmojiLike(ctx context.Context, messageID, emojiID string) error {
	for _, value := range []string{messageID, emojiID} {
		if strings.TrimSpace(value) == "" || len(value) > 64 {
			return ErrInvalidEvent
		}
	}
	return c.call(ctx, "/set_msg_emoji_like", map[string]any{"message_id": messageID, "emoji_id": emojiID})
}
