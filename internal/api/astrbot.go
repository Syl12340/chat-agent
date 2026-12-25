package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	channelstore "chat-agent/internal/channel"
	astrbotwire "chat-agent/internal/channel/astrbot"
	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
	"chat-agent/internal/webtools"
)

var astrBotAttachmentClient = webtools.NewPublicHTTPClient()

type AstrBotConfig struct {
	Enabled      bool
	Secret       string
	RoleID       string
	AllowGroups  bool
	MaxBodyBytes int64
	ClaimTimeout time.Duration
}

type astrBotIntegration struct {
	server       *Server
	config       AstrBotConfig
	store        *channelstore.Store
	mu           sync.Mutex
	timers       map[string]*time.Timer
	lastEventAt  *time.Time
	lastPollAt   *time.Time
	lastAckAt    *time.Time
	lastPlatform string
}

type astrBotStatus struct {
	RoleID       string     `json:"role_id"`
	AllowGroups  bool       `json:"allow_groups"`
	LastEventAt  *time.Time `json:"last_event_at,omitempty"`
	LastPollAt   *time.Time `json:"last_poll_at,omitempty"`
	LastAckAt    *time.Time `json:"last_ack_at,omitempty"`
	LastPlatform string     `json:"last_platform,omitempty"`
	Ready        bool       `json:"ready"`
	Issues       []string   `json:"issues"`
}

func (a *astrBotIntegration) status() astrBotStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	issues := []string{}
	if a.lastPollAt == nil {
		issues = append(issues, "AstrBot 插件尚未轮询投递接口")
	}
	if a.lastEventAt == nil {
		issues = append(issues, "尚未收到已验签的 AstrBot 消息")
	}
	if a.lastAckAt == nil {
		issues = append(issues, "尚未收到 AstrBot 发送结果回执")
	}
	if a.lastPlatform != "" && a.lastPlatform != "aiocqhttp" {
		issues = append(issues, "首版只验收 aiocqhttp 私聊文本")
	}
	return astrBotStatus{RoleID: a.config.RoleID, AllowGroups: a.config.AllowGroups, LastEventAt: a.lastEventAt, LastPollAt: a.lastPollAt, LastAckAt: a.lastAckAt, LastPlatform: a.lastPlatform, Ready: len(issues) == 0, Issues: issues}
}

func (a *astrBotIntegration) observe(kind, platform string) {
	now := time.Now().UTC()
	a.mu.Lock()
	switch kind {
	case "event":
		a.lastEventAt, a.lastPlatform = &now, platform
	case "poll":
		a.lastPollAt = &now
	case "ack":
		a.lastAckAt = &now
	}
	a.mu.Unlock()
}

func newAstrBotIntegration(server *Server, cfg AstrBotConfig, dir string) (_ *astrBotIntegration, err error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.RoleID == "" {
		cfg.RoleID = "companion"
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 128 << 10
	}
	if cfg.ClaimTimeout <= 0 {
		cfg.ClaimTimeout = time.Minute
	}
	if len(cfg.Secret) < 32 || cfg.MaxBodyBytes > 1<<20 || cfg.ClaimTimeout < 10*time.Second || cfg.ClaimTimeout > 10*time.Minute {
		return nil, errors.New("invalid AstrBot bridge secret, body limit or claim timeout")
	}
	if _, err := server.roles.Load(cfg.RoleID); err != nil {
		return nil, errors.New("invalid AstrBot role")
	}
	store, err := channelstore.OpenStore(dir)
	if err != nil {
		return nil, server.isolateArchive("astrbot", err)
	}
	integration := &astrBotIntegration{server: server, config: cfg, store: store, timers: map[string]*time.Timer{}}
	defer func() {
		if err != nil {
			_ = store.Close()
		}
	}()
	if err = integration.reconcile(); err != nil {
		return nil, err
	}
	return integration, nil
}

func (a *astrBotIntegration) TurnCompleted(_ context.Context, item TurnCompletion) error {
	mapping, ok := a.store.MappingForSession(item.SessionID)
	if !ok || item.Origin.Kind != "channel" || item.Origin.Platform != mapping.Key.Platform || item.Origin.AccountID != mapping.Key.AccountID || item.Origin.ConversationKind != mapping.Key.ConversationKind || item.Origin.ConversationID != mapping.Key.ConversationID {
		return nil
	}
	var source channelstore.InboxRecord
	for _, requestID := range item.RequestIDs {
		if in, ok := a.store.InboxForRequest(item.SessionID, requestID); ok && !in.ReceivedAt.Before(source.ReceivedAt) {
			source = in
		}
	}
	if source.RequestID == "" {
		return nil
	}
	text := channelstore.RenderText(item.Text)
	if text == "" {
		text = "[回复只包含当前消息渠道无法展示的内容，请在 chat-agent 网页中查看。]"
	}
	_, _, err := a.store.SettleDelivery(channelstore.DeliveryIntent{Platform: mapping.Key.Platform, AccountID: mapping.Key.AccountID, ConversationKind: mapping.Key.ConversationKind, SessionID: item.SessionID, RequestID: item.RequestID, TargetID: mapping.Key.ConversationID, ReplySource: &source, Text: text}, item.RequestIDs)
	return err
}

func (a *astrBotIntegration) reconcile() error {
	return a.server.reconcileChannel(a.store, a)
}

func (s *Server) astrBotWebhook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, s.astrbot.config.MaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil || int64(len(body)) > s.astrbot.config.MaxBodyBytes {
		fail(w, http.StatusRequestEntityTooLarge, "AstrBot 事件过大")
		return
	}
	if !astrbotwire.VerifySignature(s.astrbot.config.Secret, body, r.Header.Get("X-Chat-Agent-Signature")) {
		fail(w, http.StatusUnauthorized, "AstrBot 网关验签失败")
		return
	}
	envelope, err := astrbotwire.Decode(body)
	if err != nil {
		fail(w, http.StatusBadRequest, "AstrBot 事件无效")
		return
	}
	s.astrbot.observe("event", envelope.Platform)
	if envelope.Conversation.Kind == "group" && !s.astrbot.config.AllowGroups {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var bindingVersion int64
	if envelope.Conversation.Kind == "private" {
		identity, bound, bindErr := s.bindChannelIdentity(envelope)
		if _, isBind := linkCommand(envelope.Message.Text); isBind {
			reply := "绑定成功，以后可以通过 AstrBot 的这个账号继续和 chat-agent 聊天。"
			if bindErr != nil {
				reply = channelIdentityFailure(bindErr)
			}
			writeJSON(w, http.StatusOK, map[string]any{"accepted": bindErr == nil, "reply": reply})
			return
		}
		if bindErr != nil || !bound || identity.PrincipalID != ownerPrincipalID {
			writeJSON(w, http.StatusForbidden, map[string]any{"accepted": false, "reply": "请先在 chat-agent 的设置中生成绑定码，再发送：绑定 <绑定码>"})
			return
		}
		bindingVersion = identity.VerifiedAt.UnixNano()
	}
	inbox, duplicate, err := s.astrbot.store.AcceptBound(envelope, envelope.EventID, bindingVersion)
	if err != nil {
		if errors.Is(err, channelstore.ErrConflict) {
			fail(w, http.StatusConflict, "AstrBot 事件标识冲突")
		} else {
			fail(w, http.StatusServiceUnavailable, "AstrBot Inbox 暂时不可用")
		}
		return
	}
	if duplicate && inbox.State != "accepted" {
		writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "duplicate": true, "state": inbox.State, "event_id": envelope.EventID})
		return
	}
	mapping, sess, err := s.ensureAstrBotSession(envelope)
	if err != nil {
		_ = s.astrbot.store.SetInboxState(envelope.EventID, "needs_attention", "")
		fail(w, http.StatusServiceUnavailable, "AstrBot 会话暂时不可用")
		return
	}
	origin := turns.TurnOrigin{BindingVersion: bindingVersion, Kind: "channel", Platform: envelope.Platform, AccountID: envelope.AccountID, ConversationKind: envelope.Conversation.Kind, ConversationID: envelope.Conversation.ID, SenderID: envelope.Sender.ID}
	content := envelope.Message.Text
	choice := s.attachmentChatSelection(mapping.SessionID, envelope.Message.Attachments)
	content, images := s.prepareChannelAttachments(r.Context(), sess.RoleID(), mapping.SessionID, content, envelope.Message.Attachments, choice.Vision,
		"\n\n[AstrBot 附件接收结果]\n", func(ctx context.Context, item channelstore.Attachment) ([]byte, error) {
			return fetchChannelAttachment(ctx, astrBotAttachmentClient, item)
		})
	input := TurnSubmission{SessionID: mapping.SessionID, RequestID: envelope.EventID, Content: content, Mode: "auto", Origin: origin, inbox: s.astrbot.store, Images: images}
	if len(images) > 0 {
		input.Model = choice.Model
	}
	_, _, err = s.SubmitTurn(r.Context(), input)
	if err != nil {
		_ = s.astrbot.store.SetInboxState(envelope.EventID, "needs_attention", mapping.SessionID)
		turnSubmissionFailure(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "duplicate": duplicate, "state": "queued", "event_id": envelope.EventID, "session_id": mapping.SessionID})
}

func (s *Server) ensureAstrBotSession(envelope channelstore.Envelope) (channelstore.Mapping, *probe.Session, error) {
	key := channelstore.ConversationKey{Platform: envelope.Platform, AccountID: envelope.AccountID, ConversationKind: envelope.Conversation.Kind, ConversationID: envelope.Conversation.ID, RoleID: s.astrbot.config.RoleID}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return channelstore.Mapping{}, nil, err
	}
	mapping, _, err := s.astrbot.store.ProvisionMapping(key, hex.EncodeToString(random[:]))
	if err != nil {
		return channelstore.Mapping{}, nil, err
	}
	_, historyErr := s.runtime.HistoryPath(mapping.SessionID)
	if errors.Is(historyErr, os.ErrNotExist) && mapping.State == "provisioning" {
		historyErr = s.runtime.Create(mapping.SessionID, key.RoleID)
	}
	if historyErr != nil {
		return channelstore.Mapping{}, nil, historyErr
	}
	if err := s.markChannelAudience(key, mapping.SessionID); err != nil {
		return channelstore.Mapping{}, nil, err
	}
	sess, err := s.session(mapping.SessionID)
	if err != nil || sess.RoleID() != key.RoleID {
		return channelstore.Mapping{}, nil, errors.Join(errors.New("AstrBot session role mismatch"), err)
	}
	if err := s.astrbot.store.ActivateMapping(key, mapping.SessionID); err != nil {
		return channelstore.Mapping{}, nil, err
	}
	mapping.State = "active"
	return mapping, sess, nil
}

func (s *Server) astrBotNextDelivery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !astrbotwire.VerifyToken(s.astrbot.config.Secret, r.Header.Get("X-Chat-Agent-Gateway-Token")) {
		fail(w, http.StatusUnauthorized, "AstrBot 网关认证失败")
		return
	}
	s.astrbot.observe("poll", "")
	var record channelstore.OutboxRecord
	var err error
	for {
		var ok bool
		record, ok, err = s.astrbot.store.ClaimPending()
		if err != nil {
			fail(w, http.StatusServiceUnavailable, "AstrBot Outbox 暂时不可用")
			return
		}
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if s.deliveryAllowed(s.astrbot.store, record) && (record.Proactive || !s.astrbot.store.Interrupted(record)) {
			break
		}
		// An identity may be revoked after the model settled a reply but before
		// the transport claimed it. Drop that reply instead of sending after
		// revocation, then continue to the next pending record.
		if err = s.astrbot.store.SetOutboxState(record.DeliveryID, "failed"); err != nil {
			fail(w, http.StatusServiceUnavailable, "AstrBot Outbox 暂时不可用")
			return
		}
	}
	s.astrbot.mu.Lock()
	s.astrbot.timers[record.DeliveryID] = time.AfterFunc(s.astrbot.config.ClaimTimeout, func() {
		_ = s.astrbot.store.SetOutboxState(record.DeliveryID, "unknown")
		s.astrbot.mu.Lock()
		delete(s.astrbot.timers, record.DeliveryID)
		s.astrbot.mu.Unlock()
	})
	s.astrbot.mu.Unlock()
	messages := s.replyBubbles(record)
	writeJSON(w, http.StatusOK, map[string]any{"delivery_id": record.DeliveryID, "progress_receipts": true, "target": record.TargetID, "source_message_id": record.ReplyTo, "conversation_kind": record.Conversation, "messages": messages, "proactive": record.Proactive})
}

func (s *Server) astrBotAckDelivery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !astrbotwire.VerifySignature(s.astrbot.config.Secret, body, r.Header.Get("X-Chat-Agent-Signature")) {
		fail(w, http.StatusUnauthorized, "AstrBot 回执验签失败")
		return
	}
	var input struct {
		DeliveryID string `json:"delivery_id"`
		Confirmed  int    `json:"confirmed_bubbles"`
		Planned    int    `json:"planned_bubbles"`
		State      string `json:"state"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	var extra any
	id := r.PathValue("delivery")
	if decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF || input.DeliveryID != id || input.State != "sent" && input.State != "failed" && input.State != "unknown" {
		fail(w, http.StatusBadRequest, "AstrBot 回执无效")
		return
	}
	if input.Planned != 0 || input.Confirmed != 0 {
		if input.Planned < 1 || input.Planned > channelstore.MaxReplyBubbles || input.Confirmed < 0 || input.Confirmed > input.Planned ||
			input.State == "sent" && input.Confirmed != input.Planned || input.State == "failed" && input.Confirmed != 0 {
			fail(w, http.StatusConflict, "分段回执与当前投递不一致")
			return
		}
	}
	// Progress and settlement are one locked step: a claim timeout landing between two
	// calls must not leave counts without a verdict, or a verdict without its counts.
	if err := s.astrbot.store.AcknowledgeDeliveryWithProgress(id, input.State, input.Confirmed, input.Planned); err != nil {
		if errors.Is(err, channelstore.ErrNotFound) {
			fail(w, http.StatusNotFound, "AstrBot delivery 不存在")
		} else {
			fail(w, http.StatusConflict, "AstrBot delivery 状态已变化")
		}
		return
	}
	s.astrbot.observe("ack", "")
	s.astrbot.mu.Lock()
	if timer := s.astrbot.timers[id]; timer != nil {
		timer.Stop()
		delete(s.astrbot.timers, id)
	}
	s.astrbot.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *astrBotIntegration) Close() error {
	a.mu.Lock()
	for _, timer := range a.timers {
		timer.Stop()
	}
	a.timers = map[string]*time.Timer{}
	a.mu.Unlock()
	return a.store.Close()
}
