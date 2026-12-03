package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	channelstore "chat-agent/internal/channel"
	"chat-agent/internal/channel/onebot"
	"chat-agent/internal/companion"
	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

type OneBotConfig struct {
	Enabled       bool
	AccountID     string
	OwnerID       string
	IngressSecret string
	ActionBaseURL string
	ActionToken   string
	RoleID        string
	Timeout       time.Duration
	MaxBodyBytes  int64
	// GroupIDs are the groups this deployment answers in. Empty means private chat
	// only, which stays the default: joining a group is not consent to speak in it.
	GroupIDs []string
}

type multiCompletionObserver []TurnCompletionObserver

func (observers multiCompletionObserver) TurnCompleted(ctx context.Context, item TurnCompletion) error {
	for _, observer := range observers {
		if err := observer.TurnCompleted(ctx, item); err != nil {
			return err
		}
	}
	return nil
}

func combineCompletionObservers(configured TurnCompletionObserver, integrations ...TurnCompletionObserver) TurnCompletionObserver {
	observers := multiCompletionObserver{}
	for _, integration := range integrations {
		if integration != nil {
			observers = append(observers, integration)
		}
	}
	if configured != nil {
		observers = append(observers, configured)
	}
	if len(observers) == 0 {
		return nil
	}
	return observers
}

// bubbleSender is the part of the OneBot action client a reply actually needs.
// Keeping it an interface lets the pacing behaviour — including stopping a reply
// halfway because the person wrote again — be tested without an HTTP provider
// standing in for QQ.
type bubbleSender interface {
	SendText(ctx context.Context, conversation, targetID, text string) error
	SendPoke(ctx context.Context, conversation, chatID, targetID string) error
	SendImageFile(ctx context.Context, conversation, targetID, path string) error
}

type oneBotIntegration struct {
	server *Server
	config OneBotConfig
	store  *channelstore.Store
	client bubbleSender
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
	close  sync.Once

	// bionic holds the per-chat habits. Nil means every chat runs on defaults,
	// which is what a test wants and what a store that failed to open degrades to.
	bionic *channelstore.BionicSettings
	// stickers is the character's own reaction images. Nil sends no stickers.
	stickers *companion.StickerVault
	// gate decides whether an un-addressed group message deserves an answer.
	gate *channelstore.ReplyGate
	// repliedAt records the last time the character spoke in a chat, which the gate
	// reads as a cooldown so it does not answer twice in a row.
	repliedMu sync.Mutex
	repliedAt map[string]time.Time

	// Typing rhythm. jitter is nil where a test wants fixed delays; lastArrival
	// records when a person last spoke in a session, so a half-sent reply can stop
	// instead of talking over them. waitFor is how the pause between bubbles is
	// spent; nil means real time, and a test substitutes an instant one.
	jitter      func() float64
	waitFor     func(context.Context, time.Duration) bool
	arrivalMu   sync.Mutex
	lastArrival map[string]time.Time
}

func newOneBotIntegration(server *Server, cfg OneBotConfig, dir string) (_ *oneBotIntegration, err error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if cfg.RoleID == "" {
		cfg.RoleID = "companion"
	}
	if cfg.ActionBaseURL == "" {
		cfg.ActionBaseURL = "http://127.0.0.1:13000/"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 256 << 10
	}
	if !decimalIdentity(cfg.AccountID) || !decimalIdentity(cfg.OwnerID) || cfg.AccountID == cfg.OwnerID || len(cfg.IngressSecret) < 32 || len(cfg.ActionToken) < 32 || cfg.MaxBodyBytes > 1<<20 {
		return nil, errors.New("invalid OneBot identity, credential or body limit")
	}
	if _, err := server.roles.Load(cfg.RoleID); err != nil {
		return nil, errors.New("invalid OneBot role")
	}
	client, err := onebot.NewActionClient(onebot.ActionConfig{BaseURL: cfg.ActionBaseURL, Token: cfg.ActionToken, Timeout: cfg.Timeout})
	if err != nil {
		return nil, err
	}
	store, err := channelstore.OpenStore(dir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(server.workCtx)
	// Per-chat habits live beside the channel store. A failure here is not fatal:
	// the character falls back to its defaults rather than refusing to start.
	bionic, bionicErr := channelstore.OpenBionicSettings(dir)
	if bionicErr != nil {
		log.Printf("OneBot bionic settings unavailable, using defaults")
		bionic = nil
	}
	// A vault that fails to load means no stickers, not a broken channel.
	stickers, stickerErr := companion.OpenStickerVault(filepath.Join(dir, "stickers"))
	if stickerErr != nil {
		log.Printf("OneBot sticker vault unavailable, sending text only")
		stickers = nil
	}
	integration := &oneBotIntegration{
		server: server, config: cfg, store: store, client: client, ctx: ctx, cancel: cancel,
		wake: make(chan struct{}, 1), done: make(chan struct{}),
		bionic:      bionic,
		stickers:    stickers,
		jitter:      func() float64 { return mathrand.Float64()*2 - 1 },
		lastArrival: map[string]time.Time{},
		repliedAt:   map[string]time.Time{},
	}
	// The gate answers un-addressed group messages. Without a decision model it
	// falls back to the rules alone, which means: stay quiet unless addressed.
	scorer := newDecisionAttentionScorer(server.decision, cfg.RoleID)
	integration.gate = channelstore.NewReplyGate(
		channelstore.DefaultGatePolicy(), scorer,
		func() float64 { return mathrand.Float64() },
	)
	defer func() {
		if err != nil {
			cancel()
			_ = store.Close()
		}
	}()
	if err = integration.reconcile(); err != nil {
		return nil, err
	}
	go integration.dispatch()
	integration.signal()
	return integration, nil
}

func decimalIdentity(value string) bool {
	n, err := strconv.ParseUint(value, 10, 64)
	return err == nil && n > 0
}

func (o *oneBotIntegration) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *oneBotIntegration) TurnCompleted(_ context.Context, item TurnCompletion) error {
	if item.Origin.Kind == "channel" && item.Origin.Platform != "onebot-v11" {
		return nil
	}
	mapping, ok := o.store.MappingForSession(item.SessionID)
	if !ok {
		return nil
	}
	if item.Origin.Kind == "channel" && (item.Origin.AccountID != mapping.Key.AccountID || item.Origin.ConversationKind != mapping.Key.ConversationKind || item.Origin.ConversationID != mapping.Key.ConversationID) {
		return nil
	}
	originated := false
	for _, requestID := range item.RequestIDs {
		if _, ok := o.store.InboxForRequest(item.SessionID, requestID); ok {
			originated = true
			break
		}
	}
	if !originated {
		if _, ok := o.store.InboxForRequest(item.SessionID, item.RequestID); !ok {
			return nil
		}
	}
	text := channelstore.RenderText(item.Text)
	if text == "" {
		text = "[回复只包含当前消息渠道无法展示的内容，请在 chat-agent 网页中查看。]"
	}
	if _, _, err := o.store.SettleCompletion(item.SessionID, item.RequestID, mapping.Key.ConversationID, text, item.RequestIDs); err != nil {
		return err
	}
	o.signal()
	return nil
}

func (o *oneBotIntegration) reconcile() error {
	seen := map[string]bool{}
	for _, inbox := range o.store.QueuedInbox() {
		items, _, err := o.server.turns.List(inbox.SessionID)
		if err != nil {
			return err
		}
		var current *turns.Turn
		for i := range items {
			if items[i].ID == inbox.RequestID {
				current = &items[i]
				break
			}
		}
		if current == nil {
			if err := o.store.SetInboxState(inbox.EventID, "needs_attention", inbox.SessionID); err != nil {
				return err
			}
			continue
		}
		switch current.Status {
		case "completed":
			root := current.BatchID
			if root == "" {
				root = current.ID
			}
			groupKey := inbox.SessionID + ":" + root
			if seen[groupKey] {
				continue
			}
			seen[groupKey] = true
			requestIDs := []string{}
			text := ""
			for _, item := range items {
				if item.BatchID == root && item.Status == "completed" {
					requestIDs = append(requestIDs, item.ID)
				}
				if item.ID == root {
					text = item.Text
				}
			}
			if err := o.TurnCompleted(context.Background(), TurnCompletion{SessionID: inbox.SessionID, RequestID: root, RequestIDs: requestIDs, Text: text, Origin: current.Origin, CompletedAt: time.Now().UTC()}); err != nil {
				return err
			}
		case "failed", "canceled", "interrupted", "withdrawn":
			if err := o.store.FailRequests(inbox.SessionID, []string{inbox.RequestID}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *oneBotIntegration) dispatch() {
	defer close(o.done)
	for {
		select {
		case <-o.ctx.Done():
			return
		case <-o.wake:
		}
		for {
			record, ok, err := o.store.ClaimPending()
			if err != nil {
				log.Printf("OneBot outbox unavailable")
				break
			}
			if !ok {
				break
			}
			state := o.deliver(record)
			if settleErr := o.store.SetOutboxState(record.DeliveryID, state); settleErr != nil {
				log.Printf("OneBot outbox settlement failed")
				break
			}
		}
	}
}

// deliver sends one reply as paced bubbles. The reply stays one delivery intent: if
// a later bubble fails, or the person writes again mid-reply, the delivery settles
// as unknown rather than being retried, because part of it already reached the chat
// and a retry would repeat it.
func (o *oneBotIntegration) deliver(record channelstore.OutboxRecord) string {
	pace := channelstore.PlanPace(record.Text, channelstore.PaceOptions{Jitter: o.jitter, Single: !o.features(record).ChunkPacing})
	if pace.Empty() {
		return "failed"
	}
	sent := 0
	for i, bubble := range pace.Bubbles {
		if i > 0 {
			if o.superseded(record) {
				log.Printf("OneBot reply stopped after %d bubble(s): the person wrote again", sent)
				return "unknown"
			}
			if !o.wait(o.ctx, pace.Delays[i]) {
				return "unknown"
			}
		}
		if err := o.sendBubble(record, bubble, i == 0); err != nil {
			// A rejected first bubble is a real failure; anything later means the
			// reply is partly delivered, which only "unknown" describes honestly.
			if sent == 0 && (errors.Is(err, onebot.ErrActionRejected) || errors.Is(err, onebot.ErrInvalidEvent)) {
				return "failed"
			}
			return "unknown"
		}
		sent++
	}
	return "sent"
}

// sendBubble sends one bubble: its words, then the actions attached to it. An
// action with nothing to say is skipped rather than guessed at — poking whoever
// the runtime happened to think of is worse than not poking.
func (o *oneBotIntegration) sendBubble(record channelstore.OutboxRecord, bubble channelstore.Bubble, first bool) error {
	if text := bubble.Text(); text != "" {
		if err := o.sendWords(record, text, first); err != nil {
			return err
		}
	}
	for _, action := range bubble.Actions() {
		switch action.Type {
		case channelstore.SegPoke:
			target := action.TargetID
			if target == "" && record.Conversation != "group" {
				// In a direct message there is exactly one other person.
				target = record.TargetID
			}
			if target == "" {
				continue
			}
			if err := o.client.SendPoke(o.ctx, record.Conversation, record.TargetID, target); err != nil {
				return err
			}
		case channelstore.SegSticker:
			if !o.features(record).Stickers {
				continue
			}
			sticker, ok := o.stickers.Find(action.Caption)
			if !ok {
				// The character asked for a feeling its vault has no picture for.
				// Sending a different one would say something it did not mean.
				continue
			}
			if err := o.client.SendImageFile(o.ctx, record.Conversation, record.TargetID, o.stickers.Path(sticker)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *oneBotIntegration) sendWords(record channelstore.OutboxRecord, text string, first bool) error {
	if group, ok := o.client.(interface {
		SendGroupReply(context.Context, string, string, string, string) error
	}); ok && first && record.Conversation == "group" && o.store != nil {
		inbox, found := o.store.InboxForRequest(record.SessionID, record.RequestID)
		if found && inbox.Envelope != nil && inbox.Envelope.Conversation.ID == record.TargetID {
			return group.SendGroupReply(o.ctx, record.TargetID, inbox.Envelope.Message.ID, inbox.Envelope.Sender.ID, text)
		}
	}
	return o.client.SendText(o.ctx, record.Conversation, record.TargetID, text)
}

// channelReplyCooldown is how long the character stays quiet after speaking in a
// group. Answering twice in a row reads as piling on even when both messages were
// fair to answer.
const channelReplyCooldown = 20 * time.Second

// inCooldown reports whether the character spoke in this chat recently.
func (o *oneBotIntegration) inCooldown(chatID string) bool {
	o.repliedMu.Lock()
	defer o.repliedMu.Unlock()
	at, ok := o.repliedAt[chatID]
	return ok && time.Since(at) < channelReplyCooldown
}

// markReplied records that the character is about to speak in this chat.
func (o *oneBotIntegration) markReplied(chatID string) {
	if chatID == "" {
		return
	}
	o.repliedMu.Lock()
	o.repliedAt[chatID] = time.Now()
	o.repliedMu.Unlock()
}

// features returns the habits configured for the chat this delivery belongs to.
func (o *oneBotIntegration) features(record channelstore.OutboxRecord) channelstore.BionicFeatures {
	kind := record.Conversation
	if kind == "" {
		kind = "private"
	}
	return o.bionic.Get(channelstore.BionicScope{
		Platform:         "onebot-v11",
		AccountID:        o.config.AccountID,
		ConversationKind: kind,
		ConversationID:   record.TargetID,
	})
}

// wait pauses between bubbles, reporting false when the reply should stop.
func (o *oneBotIntegration) wait(ctx context.Context, delay time.Duration) bool {
	if o.waitFor != nil {
		return o.waitFor(ctx, delay)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// superseded reports whether the person wrote again after this reply was created.
func (o *oneBotIntegration) superseded(record channelstore.OutboxRecord) bool {
	o.arrivalMu.Lock()
	defer o.arrivalMu.Unlock()
	at, ok := o.lastArrival[record.SessionID]
	return ok && at.After(record.CreatedAt)
}

// markArrival records that a person spoke, so an in-flight reply can yield to them.
func (o *oneBotIntegration) markArrival(sessionID string) {
	if sessionID == "" {
		return
	}
	o.arrivalMu.Lock()
	o.lastArrival[sessionID] = time.Now()
	o.arrivalMu.Unlock()
}

func (o *oneBotIntegration) Close(ctx context.Context) error {
	o.close.Do(o.cancel)
	select {
	case <-o.done:
		return o.store.Close()
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

func (s *Server) oneBotWebhook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.onebot == nil {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.onebot.config.MaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil || int64(len(body)) > s.onebot.config.MaxBodyBytes {
		fail(w, http.StatusRequestEntityTooLarge, "OneBot 事件过大")
		return
	}
	if !onebot.VerifySignature(s.onebot.config.IngressSecret, body, r.Header.Get("X-Signature")) {
		fail(w, http.StatusUnauthorized, "OneBot 验签失败")
		return
	}
	envelope, rich, err := onebot.NormalizeEvent(body, r.Header.Get("X-Self-ID"), onebot.WebhookConfig{AccountID: s.onebot.config.AccountID, OwnerID: s.onebot.config.OwnerID, GroupIDs: s.onebot.config.GroupIDs})
	if err != nil {
		if errors.Is(err, onebot.ErrIgnoredEvent) || errors.Is(err, onebot.ErrUnsupported) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fail(w, http.StatusBadRequest, "OneBot 事件无效")
		return
	}
	// In a group the character speaks only when the gate says so: being addressed
	// always wins, and anything else has to clear the attention gate.
	if rich.Scope == "group" && !rich.Mentioned {
		verdict := s.onebot.gate.Decide(r.Context(), channelstore.Attention{
			Scope:      "group",
			Addressed:  false,
			InCooldown: s.onebot.inCooldown(rich.ChatID),
			Text:       rich.Text(),
		})
		if verdict.Action != channelstore.ActionReply {
			// A reaction needs an emoji the deployment has not chosen yet, so it is
			// recorded rather than sent: a guess would put a wrong face on a joke.
			if verdict.Action == channelstore.ActionReact {
				log.Printf("OneBot attention: reaction wanted in group %s (%s)", rich.ChatID, verdict.Reason)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.onebot.markReplied(rich.ChatID)
	}
	inbox, duplicate, err := s.onebot.store.Accept(envelope, envelope.EventID)
	if err != nil {
		if errors.Is(err, channelstore.ErrConflict) {
			fail(w, http.StatusConflict, "OneBot 事件标识冲突")
		} else {
			fail(w, http.StatusServiceUnavailable, "OneBot Inbox 暂时不可用")
		}
		return
	}
	if duplicate && inbox.State != "accepted" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	mapping, sess, err := s.ensureOneBotSession(envelope)
	if err != nil {
		_ = s.onebot.store.SetInboxState(envelope.EventID, "needs_attention", "")
		fail(w, http.StatusServiceUnavailable, "OneBot 会话暂时不可用")
		return
	}
	// A reply that is still being typed should yield to the person who just wrote.
	s.onebot.markArrival(mapping.SessionID)
	if strings.TrimSpace(envelope.Message.Text) == "/continue" {
		if err := s.onebot.store.SetInboxState(envelope.EventID, "queued", mapping.SessionID); err != nil {
			fail(w, http.StatusServiceUnavailable, "OneBot Inbox 暂时不可用")
			return
		}
		if err := s.resumeOneBotSession(mapping.SessionID, sess); err != nil {
			_ = s.onebot.store.SetInboxState(envelope.EventID, "needs_attention", mapping.SessionID)
			fail(w, http.StatusConflict, "当前队列不能继续")
			return
		}
		if err := s.onebot.store.CompleteRequests(mapping.SessionID, []string{envelope.EventID}); err != nil {
			fail(w, http.StatusServiceUnavailable, "OneBot Inbox 暂时不可用")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	origin := turns.TurnOrigin{Kind: "channel", Platform: envelope.Platform, AccountID: envelope.AccountID, ConversationKind: envelope.Conversation.Kind, ConversationID: envelope.Conversation.ID, SenderID: envelope.Sender.ID}
	_, _, err = s.SubmitTurn(r.Context(), TurnSubmission{SessionID: mapping.SessionID, RequestID: envelope.EventID, Content: envelope.Message.Text, Mode: "auto", Origin: origin, DeferStart: true})
	if err != nil {
		_ = s.onebot.store.SetInboxState(envelope.EventID, "needs_attention", mapping.SessionID)
		turnSubmissionFailure(w, err)
		return
	}
	if err := s.onebot.store.SetInboxState(envelope.EventID, "queued", mapping.SessionID); err != nil {
		fail(w, http.StatusServiceUnavailable, "OneBot Inbox 暂时不可用")
		return
	}
	if err := s.startSubmittedTurn(mapping.SessionID, sess); err != nil {
		_ = s.onebot.store.SetInboxState(envelope.EventID, "needs_attention", mapping.SessionID)
		fail(w, http.StatusServiceUnavailable, "OneBot 队列等待显式继续")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ensureOneBotSession(envelope channelstore.Envelope) (channelstore.Mapping, *probe.Session, error) {
	key := channelstore.ConversationKey{Platform: envelope.Platform, AccountID: envelope.AccountID, ConversationKind: envelope.Conversation.Kind, ConversationID: envelope.Conversation.ID, RoleID: s.onebot.config.RoleID}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return channelstore.Mapping{}, nil, err
	}
	mapping, _, err := s.onebot.store.ProvisionMapping(key, hex.EncodeToString(random[:]))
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
		return channelstore.Mapping{}, nil, errors.Join(errors.New("OneBot session role mismatch"), err)
	}
	if err := s.onebot.store.ActivateMapping(key, mapping.SessionID); err != nil {
		return channelstore.Mapping{}, nil, err
	}
	mapping.State = "active"
	return mapping, sess, nil
}

func (s *Server) resumeOneBotSession(sessionID string, sess *probe.Session) error {
	pending, _, err := s.turns.HasQueued(sessionID)
	if err != nil || !pending {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return errors.New("server closing")
	}
	if s.runs[sessionID] != nil {
		return nil
	}
	if len(s.runs) >= 4 {
		return errors.New("model worker limit reached")
	}
	if err := s.turns.Pause(sessionID, false); err != nil {
		return err
	}
	s.startTurnWorkerLocked(sessionID, sess)
	return nil
}
