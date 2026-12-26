package channel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/storage"
)

const (
	storeVersion = 2
	storeLimit   = 4096
	storeMaxSize = 32 << 20
)

var (
	ErrConflict = errors.New("channel identity or payload conflict")
	ErrClosed   = errors.New("channel store closed")
	ErrLimit    = errors.New("channel store limit reached")
	ErrNotFound = errors.New("channel record not found")
)

type diskState struct {
	Version  int                     `json:"version"`
	Mappings map[string]Mapping      `json:"mappings"`
	Inbox    map[string]InboxRecord  `json:"inbox"`
	Outbox   map[string]OutboxRecord `json:"outbox"`
}

type Store struct {
	mu       sync.Mutex
	dir      string
	lock     string
	state    diskState
	receipts diskState
	closed   bool
}

type DeliveryIntent struct {
	Platform         string
	AccountID        string
	ConversationKind string
	SessionID        string
	RequestID        string
	TargetID         string
	ReplyTo          string
	// Correlate a bridge reply with the latest inbound message in its batch.
	// This metadata must not change the delivery ID across upgrades.
	ReplySource *InboxRecord
	Text        string
	Proactive   bool
}

type StoreStats struct {
	Mappings int            `json:"mappings"`
	Inbox    map[string]int `json:"inbox"`
	Outbox   map[string]int `json:"outbox"`
}

func deliveryIdentity(intent DeliveryIntent, platform, kind string) string {
	// Preserve the deployed OneBot P0-P2 identity exactly. Reconciliation after
	// an upgrade must find the old settled record rather than sending it again.
	if platform == "onebot-v11" && kind == "private" && intent.ReplyTo == "" && !intent.Proactive {
		return "onebot-delivery:" + intent.SessionID + ":" + intent.RequestID + ":" + intent.TargetID
	}
	return strings.Join([]string{"channel-delivery-v2", platform, intent.AccountID, kind, intent.SessionID, intent.RequestID, intent.TargetID, intent.ReplyTo}, "\x00")
}

type ReceiptError struct {
	Err      error
	Mappings []Mapping
}

func (e *ReceiptError) Error() string { return e.Err.Error() }
func (e *ReceiptError) Unwrap() error { return e.Err }
func OpenStore(dir string) (_ *Store, err error) {
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := filepath.Join(dir, ".store.lock")
	if err := storage.ClaimLock(lock); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, lock: lock, state: diskState{Version: storeVersion, Mappings: map[string]Mapping{}, Inbox: map[string]InboxRecord{}, Outbox: map[string]OutboxRecord{}}}
	defer func() {
		if err != nil {
			_ = s.Close()
		}
	}()

	data, readErr := os.ReadFile(filepath.Join(dir, "state.json"))
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	if readErr == nil && (len(data) > storeMaxSize || decodeState(data, &s.state) != nil || !validState(s.state)) {
		return nil, errors.New("invalid channel store")
	}
	if err = s.loadReceipts(); err != nil {
		return nil, &ReceiptError{Err: err, Mappings: s.Mappings()}
	}
	changed := false
	now := time.Now().UTC()
	for key, record := range s.state.Inbox {
		if record.State == "accepted" {
			record.State = "needs_attention"
			record.UpdatedAt = now
			s.state.Inbox[key] = record
			changed = true
		}
	}
	for key, record := range s.state.Outbox {
		if record.State == "sending" {
			record.State = "unknown"
			record.UpdatedAt = now
			s.state.Outbox[key] = record
			changed = true
		}
	}
	if changed {
		if err = s.saveLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func decodeState(data []byte, state *diskState) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(state); err != nil {
		return err
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("trailing channel state")
	}
	return nil
}

func validState(state diskState) bool {
	if (state.Version != 1 && state.Version != storeVersion) || state.Mappings == nil || state.Inbox == nil || state.Outbox == nil || len(state.Mappings) > storeLimit || len(state.Inbox) > storeLimit || len(state.Outbox) > storeLimit {
		return false
	}
	for key, mapping := range state.Mappings {
		want, err := MappingID(mapping.Key)
		if err != nil || key != want || !storage.ValidID(mapping.SessionID) || (mapping.State != "provisioning" && mapping.State != "active") || mapping.UpdatedAt.IsZero() {
			return false
		}
	}
	for key, record := range state.Inbox {
		if key != record.EventID || !storage.ValidID(key) || !storage.ValidID(record.RequestID) || len(record.PayloadSHA256) != 64 || record.ReceivedAt.IsZero() || record.UpdatedAt.IsZero() {
			return false
		}
		switch record.State {
		case "accepted":
			// Nothing has consumed it yet, so the replayable envelope must be here.
			if record.Envelope == nil || record.Envelope.Validate() != nil {
				return false
			}
		case "needs_attention":
			// Reachable from accepted (envelope kept) and from queued (the envelope is
			// dropped on the way into queued), so it may be absent. Requiring it here
			// rejected state this store had written itself: the process kept the file
			// in memory and only failed on the next restart.
			if record.Envelope != nil && record.Envelope.Validate() != nil {
				return false
			}
		case "queued", "completed", "failed":
		default:
			return false
		}
	}
	for key, record := range state.Outbox {
		if key != record.DeliveryID || !storage.ValidID(key) || !storage.ValidID(record.SessionID) || !storage.ValidID(record.RequestID) || record.TargetID == "" || len(record.ContentSHA256) != 64 || record.CreatedAt.IsZero() || record.UpdatedAt.IsZero() {
			return false
		}
		switch record.State {
		case "pending", "sending", "unknown":
			if strings.TrimSpace(record.Text) == "" || len(record.Text) > 64<<10 {
				return false
			}
		case "sent", "failed":
		default:
			return false
		}
	}
	return true
}

func (s *Store) saveLocked() error {
	if s.closed {
		return ErrClosed
	}
	s.state.Version = storeVersion
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	if len(data) > storeMaxSize {
		return ErrLimit
	}
	return storage.Replace(filepath.Join(s.dir, "state.json"), data)
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return os.Remove(s.lock)
}

func (s *Store) Accept(envelope Envelope, requestID string) (InboxRecord, bool, error) {
	return s.AcceptBound(envelope, requestID, 0)
}
func (s *Store) AcceptBound(envelope Envelope, requestID string, bindingVersion int64) (InboxRecord, bool, error) {
	if envelope.Validate() != nil || !storage.ValidID(requestID) || envelope.EventID != requestID {
		return InboxRecord{}, false, ErrInvalidEnvelope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return InboxRecord{}, false, ErrClosed
	}
	existing, ok := s.state.Inbox[envelope.EventID]
	if !ok {
		existing, ok = s.receipts.Inbox[envelope.EventID]
	}
	if ok {
		if existing.PayloadSHA256 != envelope.PayloadSHA256 || existing.RequestID != requestID {
			return InboxRecord{}, false, ErrConflict
		}
		return existing, true, nil
	}
	if len(s.state.Inbox) >= storeLimit {
		if err := s.archiveSettled(true); err != nil {
			return InboxRecord{}, false, err
		}
	}
	now := time.Now().UTC()
	copyEnvelope := envelope
	record := InboxRecord{RecipientID: envelope.Sender.ID, BindingVersion: bindingVersion, Version: storeVersion, EventID: envelope.EventID, RequestID: requestID, Platform: envelope.Platform, AccountID: envelope.AccountID, Conversation: envelope.Conversation.Kind, TargetID: envelope.Conversation.ID, ExternalID: envelope.Message.ID, PayloadSHA256: envelope.PayloadSHA256, State: "accepted", ReceivedAt: envelope.ReceivedAt, UpdatedAt: now, Envelope: &copyEnvelope}
	s.state.Inbox[record.EventID] = record
	if err := s.saveLocked(); err != nil {
		delete(s.state.Inbox, record.EventID)
		return InboxRecord{}, false, err
	}
	return record, false, nil
}

func (s *Store) SetInboxState(eventID, state, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	record, ok := s.state.Inbox[eventID]
	if !ok {
		if _, archived := s.receipts.Inbox[eventID]; archived {
			return ErrConflict
		}
		return ErrNotFound
	}
	if !ValidInboxTransition(record.State, state) || (sessionID != "" && !storage.ValidID(sessionID)) {
		return ErrConflict
	}
	previous := record
	record.State = state
	if sessionID != "" {
		record.SessionID = sessionID
	}
	record.UpdatedAt = time.Now().UTC()
	if state == "queued" || state == "completed" || state == "failed" {
		record.Envelope = nil
	}
	var oldMapping Mapping
	var mappingID string
	if state == "queued" && record.Conversation == "private" && record.BindingVersion != 0 {
		for id, m := range s.state.Mappings {
			if m.SessionID == record.SessionID && m.Key.Platform == record.Platform && m.Key.AccountID == record.AccountID && m.Key.ConversationID == record.TargetID && m.Key.ConversationKind == record.Conversation {
				mappingID, oldMapping = id, m
				m.RecipientID, m.BindingVersion = record.RecipientID, record.BindingVersion
				s.state.Mappings[id] = m
				break
			}
		}
	}
	s.state.Inbox[eventID] = record
	if err := s.saveLocked(); err != nil {
		if mappingID != "" {
			s.state.Mappings[mappingID] = oldMapping
		}
		s.state.Inbox[eventID] = previous
		return err
	}
	return nil
}

func (s *Store) CompleteRequests(sessionID string, requestIDs []string) error {
	return s.finishRequests(sessionID, requestIDs, "completed")
}

func (s *Store) FailRequests(sessionID string, requestIDs []string) error {
	return s.finishRequests(sessionID, requestIDs, "failed")
}

func (s *Store) finishRequests(sessionID string, requestIDs []string, state string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	previous := make(map[string]InboxRecord)
	changed := false
	now := time.Now().UTC()
	for key, record := range s.state.Inbox {
		if record.SessionID != sessionID || record.State != "queued" {
			continue
		}
		for _, requestID := range requestIDs {
			if record.RequestID == requestID {
				previous[key] = record
				record.State = state
				record.UpdatedAt = now
				s.state.Inbox[key] = record
				changed = true
				break
			}
		}
	}
	if !changed {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		for key, record := range previous {
			s.state.Inbox[key] = record
		}
		return err
	}
	return nil
}

func (s *Store) QueuedInbox() []InboxRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	items := make([]InboxRecord, 0)
	for _, record := range s.state.Inbox {
		if record.State == "queued" {
			items = append(items, record)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ReceivedAt.Before(items[j].ReceivedAt) })
	return items
}

func (s *Store) ProvisionMapping(key ConversationKey, sessionID string) (Mapping, bool, error) {
	id, err := MappingID(key)
	if err != nil || !storage.ValidID(sessionID) {
		return Mapping{}, false, ErrInvalidEnvelope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Mapping{}, false, ErrClosed
	}
	if existing, ok := s.state.Mappings[id]; ok {
		return existing, false, nil
	}
	if len(s.state.Mappings) >= storeLimit {
		return Mapping{}, false, ErrLimit
	}
	mapping := Mapping{Key: key, SessionID: sessionID, State: "provisioning", UpdatedAt: time.Now().UTC()}
	s.state.Mappings[id] = mapping
	if err := s.saveLocked(); err != nil {
		delete(s.state.Mappings, id)
		return Mapping{}, false, err
	}
	return mapping, true, nil
}

func (s *Store) ActivateMapping(key ConversationKey, sessionID string) error {
	id, err := MappingID(key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mapping, ok := s.state.Mappings[id]
	if s.closed {
		return ErrClosed
	}
	if !ok || mapping.SessionID != sessionID || (mapping.State != "provisioning" && mapping.State != "active") {
		return ErrConflict
	}
	if mapping.State == "active" {
		return nil
	}
	previous := mapping
	mapping.State = "active"
	mapping.UpdatedAt = time.Now().UTC()
	s.state.Mappings[id] = mapping
	if err := s.saveLocked(); err != nil {
		s.state.Mappings[id] = previous
		return err
	}
	return nil
}

func (s *Store) MappingForSession(sessionID string) (Mapping, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Mapping{}, false
	}
	for _, mapping := range s.state.Mappings {
		if mapping.SessionID == sessionID && mapping.State == "active" {
			return mapping, true
		}
	}
	return Mapping{}, false
}

func (s *Store) Mapping(key ConversationKey) (Mapping, bool) {
	id, err := MappingID(key)
	if err != nil {
		return Mapping{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	mapping, ok := s.state.Mappings[id]
	return mapping, ok && !s.closed && mapping.State == "active"
}

func (s *Store) Mappings() []Mapping {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	items := make([]Mapping, 0, len(s.state.Mappings))
	for _, mapping := range s.state.Mappings {
		if mapping.State == "active" {
			items = append(items, mapping)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
	return items
}

// RelinkMapping moves future provider messages to an existing CA session. It
// does not copy or delete either transcript, so handoff is explicit and safe.
func (s *Store) RelinkMapping(key ConversationKey, sessionID string) error {
	id, err := MappingID(key)
	if err != nil || !storage.ValidID(sessionID) {
		return ErrInvalidEnvelope
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	mapping, ok := s.state.Mappings[id]
	if !ok || mapping.State != "active" {
		return ErrNotFound
	}
	previous := mapping
	mapping.SessionID = sessionID
	mapping.UpdatedAt = time.Now().UTC()
	s.state.Mappings[id] = mapping
	if err := s.saveLocked(); err != nil {
		s.state.Mappings[id] = previous
		return err
	}
	return nil
}

// InboxForRequest proves that a completed turn originated from this channel.
// App-originated turns in a channel-bound session therefore never leak out.
func (s *Store) InboxForRequest(sessionID, requestID string) (InboxRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return InboxRecord{}, false
	}
	for _, record := range s.state.Inbox {
		if record.SessionID == sessionID && record.RequestID == requestID {
			return record, true
		}
	}
	if record, ok := s.receipts.Inbox[requestID]; ok && record.SessionID == sessionID && record.RequestID == requestID {
		return record, true
	}
	return InboxRecord{}, false
}

// LatestInbox returns the most recently received inbox record among ids for
// this session. A merged batch answers the last message it actually consumed,
// not whichever request happened to be listed first.
func (s *Store) LatestInbox(sessionID string, ids []string) (InboxRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return InboxRecord{}, false
	}
	wanted := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		wanted[id] = struct{}{}
	}
	var found InboxRecord
	ok := false
	consider := func(record InboxRecord) {
		if record.SessionID != sessionID {
			return
		}
		if _, wanted := wanted[record.RequestID]; !wanted {
			return
		}
		if !ok || record.ReceivedAt.After(found.ReceivedAt) {
			found, ok = record, true
		}
	}
	for _, record := range s.state.Inbox {
		consider(record)
	}
	for _, record := range s.receipts.Inbox {
		consider(record)
	}
	return found, ok
}

func (s *Store) CreateOutbox(sessionID, requestID, targetID, text string) (OutboxRecord, bool, error) {
	return s.CreateDelivery(DeliveryIntent{Platform: "onebot-v11", ConversationKind: "private", SessionID: sessionID, RequestID: requestID, TargetID: targetID, Text: text})
}

func (s *Store) CreateDelivery(intent DeliveryIntent) (OutboxRecord, bool, error) {
	return s.SettleDelivery(intent, nil)
}

// SettleCompletion atomically records the delivery intent and marks any
// matching channel inbox records completed. The dispatcher cannot observe the
// pending outbox before the inbox settlement is durable.
func (s *Store) SettleCompletion(sessionID, requestID, targetID, text string, requestIDs []string) (OutboxRecord, bool, error) {
	return s.SettleDelivery(DeliveryIntent{Platform: "onebot-v11", ConversationKind: "private", SessionID: sessionID, RequestID: requestID, TargetID: targetID, Text: text}, requestIDs)
}

func (s *Store) SettleDelivery(intent DeliveryIntent, requestIDs []string) (OutboxRecord, bool, error) {
	platform := strings.TrimSpace(intent.Platform)
	if platform == "" {
		platform = "onebot-v11"
	}
	kind := strings.TrimSpace(intent.ConversationKind)
	if kind == "" {
		kind = "private"
	}
	sessionID, requestID, targetID, text := intent.SessionID, intent.RequestID, intent.TargetID, intent.Text
	if !storage.ValidID(sessionID) || !storage.ValidID(requestID) || strings.TrimSpace(targetID) == "" || strings.TrimSpace(text) == "" || len(text) > 64<<10 {
		return OutboxRecord{}, false, ErrInvalidEnvelope
	}
	digest := sha256.Sum256([]byte(text))
	contentDigest := hex.EncodeToString(digest[:])
	deliveryDigest := sha256.Sum256([]byte(deliveryIdentity(intent, platform, kind)))
	deliveryID := hex.EncodeToString(deliveryDigest[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return OutboxRecord{}, false, ErrClosed
	}
	record, duplicate := s.state.Outbox[deliveryID]
	if !duplicate {
		record, duplicate = s.receipts.Outbox[deliveryID]
	}
	if duplicate {
		if record.ContentSHA256 != contentDigest || record.TargetID != targetID {
			return OutboxRecord{}, false, ErrConflict
		}
	} else {
		if len(s.state.Outbox) >= storeLimit {
			if err := s.archiveSettled(false); err != nil {
				return OutboxRecord{}, false, err
			}
		}
		now := time.Now().UTC()
		record = OutboxRecord{Version: storeVersion, DeliveryID: deliveryID, SessionID: sessionID, RequestID: requestID, Platform: platform, AccountID: intent.AccountID, Conversation: kind, TargetID: targetID, ReplyTo: intent.ReplyTo, Proactive: intent.Proactive, ContentSHA256: contentDigest, Text: text, State: "pending", CreatedAt: now, UpdatedAt: now}
		if source := intent.ReplySource; source != nil && !intent.Proactive {
			if source.SessionID != sessionID || source.TargetID != targetID || source.Platform != platform ||
				source.AccountID != intent.AccountID || source.Conversation != kind || !slices.Contains(requestIDs, source.RequestID) {
				return OutboxRecord{}, false, ErrConflict
			}
			record.ReplyTo = source.ExternalID
			if s.interruptedLocked(record, source.ReceivedAt) {
				record.State, record.Text = "failed", ""
			}
		}
		if kind == "private" {
			if intent.Proactive {
				for _, m := range s.state.Mappings {
					if m.SessionID == sessionID && m.Key.Platform == platform && m.Key.AccountID == intent.AccountID && m.Key.ConversationKind == kind && m.Key.ConversationID == targetID {
						record.RecipientID, record.BindingVersion = m.RecipientID, m.BindingVersion
						break
					}
				}
			} else {
				matched := false
				for _, in := range s.state.Inbox {
					if in.SessionID != sessionID || in.Platform != platform || in.TargetID != targetID || in.Conversation != kind || in.AccountID != intent.AccountID || (in.RequestID != requestID && !slices.Contains(requestIDs, in.RequestID)) {
						continue
					}
					if matched && (record.RecipientID != in.RecipientID || record.BindingVersion != in.BindingVersion) {
						record.State, record.Text = "failed", ""
						break
					}
					matched = true
					record.RecipientID, record.BindingVersion = in.RecipientID, in.BindingVersion
				}
			}
		}
		s.state.Outbox[deliveryID] = record
	}
	previousInbox := make(map[string]InboxRecord)
	now := time.Now().UTC()
	for key, inbox := range s.state.Inbox {
		if inbox.SessionID != sessionID || inbox.State != "queued" {
			continue
		}
		for _, id := range requestIDs {
			if inbox.RequestID == id {
				previousInbox[key] = inbox
				inbox.State = "completed"
				inbox.UpdatedAt = now
				s.state.Inbox[key] = inbox
				break
			}
		}
	}
	if duplicate && len(previousInbox) == 0 {
		return record, true, nil
	}
	if err := s.saveLocked(); err != nil {
		for key, inbox := range previousInbox {
			s.state.Inbox[key] = inbox
		}
		if !duplicate {
			delete(s.state.Outbox, deliveryID)
		}
		return OutboxRecord{}, false, err
	}
	return record, duplicate, nil
}

func (s *Store) ClaimPending() (OutboxRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return OutboxRecord{}, false, ErrClosed
	}
	items := make([]OutboxRecord, 0)
	for _, record := range s.state.Outbox {
		if record.State == "pending" {
			items = append(items, record)
		}
	}
	if len(items) == 0 {
		return OutboxRecord{}, false, nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt.Before(items[j].CreatedAt) })
	record := items[0]
	previous := record
	record.State = "sending"
	record.UpdatedAt = time.Now().UTC()
	s.state.Outbox[record.DeliveryID] = record
	if err := s.saveLocked(); err != nil {
		s.state.Outbox[record.DeliveryID] = previous
		return OutboxRecord{}, false, err
	}
	return record, true, nil
}

func (s *Store) SetOutboxState(deliveryID, state string) error {
	return s.setOutboxState(deliveryID, state, false)
}

// A signed gateway receipt can resolve a timed-out claim without requeuing it.
func (s *Store) AcknowledgeDelivery(deliveryID, state string) error {
	if state != "sent" && state != "failed" && state != "unknown" {
		return ErrConflict
	}
	return s.setOutboxState(deliveryID, state, true)
}

func (s *Store) setOutboxState(deliveryID, state string, receipt bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	record, ok := s.state.Outbox[deliveryID]
	if !ok && receipt {
		record, ok = s.receipts.Outbox[deliveryID]
	}
	if !ok {
		if _, archived := s.receipts.Outbox[deliveryID]; archived {
			return ErrConflict
		}
		return ErrNotFound
	}
	if receipt && record.State == state {
		return nil
	}
	if !ValidOutboxTransition(record.State, state) &&
		!(receipt && record.State == "unknown" && (state == "sent" || state == "failed")) {
		return ErrConflict
	}
	previous := record
	record.State = state
	record.UpdatedAt = time.Now().UTC()
	if state == "sent" || state == "failed" {
		record.Text = ""
	}
	s.state.Outbox[deliveryID] = record
	if err := s.saveLocked(); err != nil {
		s.state.Outbox[deliveryID] = previous
		return err
	}
	return nil
}

// Stats exposes bounded operational counts without message contents or remote
// identifiers. It is used by the owner-facing channel status panel.
func (s *Store) Stats() StoreStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := StoreStats{Inbox: map[string]int{}, Outbox: map[string]int{}}
	if s.closed {
		return stats
	}
	for _, mapping := range s.state.Mappings {
		if mapping.State == "active" {
			stats.Mappings++
		}
	}
	for _, record := range s.state.Inbox {
		stats.Inbox[record.State]++
	}
	for _, record := range s.state.Outbox {
		stats.Outbox[record.State]++
	}
	for id, record := range s.receipts.Inbox {
		if _, live := s.state.Inbox[id]; !live {
			stats.Inbox[record.State]++
		}
	}
	for id, record := range s.receipts.Outbox {
		if _, live := s.state.Outbox[id]; !live {
			stats.Outbox[record.State]++
		}
	}
	return stats
}

// FailPrivateDeliveries closes every unsettled private delivery for one bot
// account when an owner identity is revoked. This is deliberately conservative:
// a single-user CA must prefer dropping a pending message over sending after
// access was withdrawn. A delivery already accepted by the platform cannot be
// recalled and remains represented by its prior/unknown terminal evidence.
func (s *Store) FailPrivateDeliveries(platform, accountID string) error {
	return s.FailRecipient(ChannelIdentity{Platform: platform, AccountID: accountID})
}
func (s *Store) FailRecipient(identity ChannelIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	previous := map[string]OutboxRecord{}
	now := time.Now().UTC()
	for key, record := range s.state.Outbox {
		if identity.RemoteUserID != "" && (record.RecipientID != identity.RemoteUserID || record.BindingVersion != identity.VerifiedAt.UnixNano() || record.State != "pending") {
			continue
		}
		if record.Platform != identity.Platform || record.AccountID != identity.AccountID || record.Conversation != "private" {
			continue
		}
		switch record.State {
		case "pending", "sending", "unknown":
			previous[key] = record
			record.State, record.Text, record.UpdatedAt = "failed", "", now
			s.state.Outbox[key] = record
		}
	}
	if len(previous) == 0 {
		return nil
	}
	if err := s.saveLocked(); err != nil {
		for key, record := range previous {
			s.state.Outbox[key] = record
		}
		return err
	}
	return nil
}
