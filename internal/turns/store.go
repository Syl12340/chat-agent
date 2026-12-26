// Package turns records bounded, durable submissions independently of the chat
// journal. Unknown/interrupted model calls are never replayed automatically.
package turns

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/media"
	"chat-agent/internal/probe"
	"chat-agent/internal/storage"
)

var ErrConflict = errors.New("request already used or state changed")
var ErrLimit = errors.New("turn queue or ledger limit reached")
var ErrNotFound = errors.New("request not found")

type ToolEvent struct {
	OperationID string `json:"operation_id,omitempty"`
	// JobKind/JobID/JobStatus keep a durable reference to an asynchronous job
	// (image render, local endpoint task) so the UI does not have to re-parse a
	// possibly truncated output to find it or its last confirmed status.
	JobKind   string                 `json:"job_kind,omitempty"`
	JobID     string                 `json:"job_id,omitempty"`
	JobStatus string                 `json:"job_status,omitempty"`
	ID        string                 `json:"id"`
	Name      string                 `json:"name"`
	Arguments string                 `json:"arguments,omitempty"`
	Output    string                 `json:"output,omitempty"`
	Error     string                 `json:"error,omitempty"`
	View      *probe.ToolView        `json:"view,omitempty"`
	Status    string                 `json:"status,omitempty"`
	ElapsedMS *int64                 `json:"elapsed_ms,omitempty"`
	Approval  *probe.ApprovalRequest `json:"approval,omitempty"`
}

// TurnOrigin is the immutable delivery audience captured when a request enters
// the queue. The zero value means the authenticated chat application. Channel
// turns persist enough identity to prevent two senders or audiences from being
// merged merely because they share a CA session.
type TurnOrigin struct {
	BindingVersion   int64  `json:"binding_version,omitempty"`
	Kind             string `json:"kind,omitempty"`
	Platform         string `json:"platform,omitempty"`
	AccountID        string `json:"account_id,omitempty"`
	ConversationKind string `json:"conversation_kind,omitempty"`
	ConversationID   string `json:"conversation_id,omitempty"`
	SenderID         string `json:"sender_id,omitempty"`
}

func (t Turn) MatchesChannelReply(text string) bool {
	return t.ChannelReplyDigest == "" || t.ChannelReplyDigest == digest(text, "channel-reply")
}

type Turn struct {
	SupplementID       string        `json:"supplement_id,omitempty"`
	ChannelReplyDigest string        `json:"channel_reply_digest,omitempty"`
	ID                 string        `json:"id"`
	Sequence           int           `json:"sequence"`
	Content            string        `json:"content"`
	Mode               string        `json:"mode"`
	Status             string        `json:"status"`
	BatchID            string        `json:"batch_id,omitempty"`
	StartIndex         int           `json:"start_index"`
	EndIndex           int           `json:"end_index"`
	Text               string        `json:"text,omitempty"`
	ReasoningContent   string        `json:"reasoning_content,omitempty"`
	Tools              []ToolEvent   `json:"tools,omitempty"`
	Error              string        `json:"error,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	Model              string        `json:"model,omitempty"`
	Thinking           string        `json:"thinking,omitempty"`
	Images             []media.Image `json:"images,omitempty"`
	Origin             TurnOrigin    `json:"origin,omitzero"`
	// Stats is what this turn cost and how fast it ran: billed tokens, cache split,
	// step count and timing. It is the zero value on turns that ran before this was
	// recorded, which is why "no measurement" reads as absent rather than as zero.
	Stats TurnStats `json:"stats,omitzero"`
	// QueueDisposition is response-only admission metadata. The store leaves it
	// empty so restart recovery remains based solely on Status and BatchID.
	QueueDisposition string `json:"queue_disposition,omitempty"`
}
type record struct {
	Turn
	Digest string `json:"digest"`
}
type state struct {
	WaitingCapacity bool     `json:"waiting_capacity,omitempty"`
	Version         int      `json:"version"`
	SessionID       string   `json:"session_id"`
	Paused          bool     `json:"paused"`
	Items           []record `json:"items"`
}

// PathResolver returns the manifest-selected turns projection for a session.
// It is intentionally a function seam so this package does not choose a
// runtime generation or fall back to a legacy file on its own.
type PathResolver func(sessionID string) (string, error)

type Store struct {
	mu          sync.Mutex
	dir, lock   string
	closed      bool
	cache       map[string]*state
	checkpoint  map[string]time.Time
	resolver    PathResolver
	paths       map[string]string
	archiveRoot string
	archives    map[string]map[string]record
}

func Open(dir string) (*Store, error) {
	return open(dir, nil)
}

func OpenResolved(dir string, resolver PathResolver) (*Store, error) {
	if resolver == nil {
		return nil, errors.New("turn path resolver is required")
	}
	return open(dir, resolver)
}

// OpenRuntime places archived receipts outside individual generations. They
// belong to the session and survive a latest-turn rewrite, but are removed
// with the session itself.
func OpenRuntime(dir, runtimeRoot string, resolver PathResolver) (*Store, error) {
	s, err := OpenResolved(dir, resolver)
	if err == nil {
		s.archiveRoot = runtimeRoot
	}
	return s, err
}

func open(dir string, resolver PathResolver) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock := filepath.Join(dir, ".store.lock")
	if err := storage.ClaimLock(lock); err != nil {
		return nil, err
	}
	return &Store{dir: dir, lock: lock, cache: map[string]*state{}, checkpoint: map[string]time.Time{}, resolver: resolver, paths: map[string]string{}, archives: map[string]map[string]record{}}, nil
}
func clone(st *state) *state {
	out := *st
	out.Items = append([]record(nil), st.Items...)
	for i := range out.Items {
		out.Items[i].Tools = append([]ToolEvent(nil), out.Items[i].Tools...)
		out.Items[i].Images = append([]media.Image(nil), out.Items[i].Images...)
	}
	return &out
}

func decodeState(id string, b []byte) (*state, bool, error) {
	if len(b) > ledgerLimit {
		return nil, false, ErrLimit
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	var st state
	var extra any
	if err := d.Decode(&st); err != nil {
		return nil, false, err
	}
	if d.Decode(&extra) != io.EOF || st.Version < 1 || st.Version > 7 || st.WaitingCapacity && st.Version < 7 || st.SessionID != id || len(st.Items) > 2048 {
		return nil, false, errors.New("invalid turn ledger")
	}
	if st.Version == 1 {
		var raw struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(b, &raw)
		for _, item := range raw.Items {
			if item["model"] != nil || item["thinking"] != nil || item["images"] != nil {
				return nil, false, errors.New("v1 ledger contains v2 fields")
			}
		}
	}
	changed := false
	// Older writers stamped v4 when a tool view was saved, even after a
	// channel turn upgraded the ledger to v5. The origin itself was preserved.
	if st.Version == 4 {
		for _, item := range st.Items {
			if item.Origin.Kind != "" {
				st.Version, changed = 5, true
				break
			}
		}
	}
	seen := map[string]bool{}
	for i := range st.Items {
		t := &st.Items[i]
		if !storage.ValidID(t.ID) || seen[t.ID] || t.Sequence != i+1 || len(t.Digest) != 64 || t.StartIndex < 0 || t.EndIndex < 0 || len(t.Content) > 64<<10 || len(t.Text) > 4<<20 || len(t.ReasoningContent) > 1<<20 || t.QueueDisposition != "" || st.Version < 3 && (t.ReasoningContent != "" || len(t.Text) > 64<<10) {
			return nil, false, errors.New("invalid turn record")
		}
		if !validOptions(t.Model, t.Thinking, t.Images) {
			return nil, false, errors.New("invalid turn options")
		}
		if (st.Version < 5 && t.Origin.Kind != "") || st.Version < 7 && t.Origin.BindingVersion != 0 || !validOrigin(t.Origin) {
			return nil, false, errors.New("invalid turn origin")
		}
		// Statistics are v6. A v5 record carrying them would be a ledger that
		// disagrees with its own version, which is how silent field loss starts.
		if st.Version < 6 && !t.Stats.isZero() {
			return nil, false, errors.New("legacy ledger contains turn statistics")
		}
		if !validTurnStats(t.Stats) {
			return nil, false, errors.New("invalid turn statistics")
		}
		for _, tool := range t.Tools {
			if st.Version < 4 && (tool.View != nil || tool.Status != "" || tool.ElapsedMS != nil || tool.Approval != nil) {
				return nil, false, errors.New("legacy ledger contains tool view fields")
			}
		}
		if t.SupplementID != "" && (st.Version < 7 || t.Status != "supplement" || t.SupplementID != probe.SupplementMessageID(id, t.ID)) {
			return nil, false, errors.New("invalid supplement reference")
		}
		seen[t.ID] = true
		switch t.Status {
		case "queued":
			if !st.Paused && (!st.WaitingCapacity || t.Origin.Kind != "channel") {
				st.Paused = true
				changed = true
			}
		case "running":
			t.Status = "interrupted"
			t.Error = "服务曾中断；没有自动重新调用模型。"
			st.Paused = true
			changed = true
		case "supplement":
			// Accepted into a turn that was already running. It is kept so a retry with
			// the same request id still matches its digest, and so the words the user
			// typed survive a restart. It never runs as a turn of its own.
		case "completed", "canceled", "failed", "interrupted", "withdrawn":
		default:
			return nil, false, errors.New("invalid turn status")
		}
		if t.Status == "interrupted" {
			for i := range t.Tools {
				tool := &t.Tools[i]
				if tool.Approval != nil && tool.Approval.ID != "" {
					tool.Approval = nil
					tool.Status, tool.Error = "unfinished", "服务中断，待确认操作已取消"
					changed = true
				}
			}
		}
	}
	if st.Paused {
		st.WaitingCapacity = false
	}
	return &st, changed, nil
}

// NormalizeLegacy validates transcript-era turns v1/v2/v3 and returns the
// restart-safe representation. Queued work remains paused and running work is
// marked interrupted; this function never executes or resumes a request.
func NormalizeLegacy(id string, b []byte) ([]byte, error) {
	st, _, err := decodeState(id, b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(st)
}

// ExportV3 retains historical tool output and strips v4 display metadata.
func ExportV3(id string, b []byte) ([]byte, error) {
	st, _, err := decodeState(id, b)
	if err != nil {
		return nil, err
	}
	for i := range st.Items {
		st.Items[i].Origin = TurnOrigin{}
		st.Items[i].ChannelReplyDigest = ""
		st.Items[i].SupplementID = ""
		// Statistics are a v6 field; an export at v3 must not carry them, or the
		// reader refuses a ledger that contradicts its own version.
		st.Items[i].Stats = TurnStats{}
		for j := range st.Items[i].Tools {
			t := &st.Items[i].Tools[j]
			t.View, t.ElapsedMS, t.Approval, t.Status = nil, nil, nil, ""
		}
	}
	st.WaitingCapacity = false
	st.Version = 3
	return json.Marshal(st)
}

func EmptyProjection(id string) ([]byte, error) {
	if !storage.ValidID(id) {
		return nil, ErrNotFound
	}
	return json.Marshal(&state{Version: 3, SessionID: id, Items: []record{}})
}
func (s *Store) save(st *state) error {
	return s.saveProjection(st, false)
}

func (s *Store) saveProjection(st *state, purge bool) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if len(b) > ledgerLimit {
		// History and run logs hold the full replies and operation receipts.
		// Reclaim only as much settled display data as the new write needs,
		// starting with the oldest rows. Live work retains its progress.
		remaining := len(b)
		for i := range st.Items {
			r := &st.Items[i]
			if r.Status == "running" || r.Status == "queued" || r.Text == "" && r.ReasoningContent == "" && len(r.Tools) == 0 {
				continue
			}
			full, err := json.Marshal(r)
			if err != nil {
				return err
			}
			r.Text, r.ReasoningContent, r.Tools = "", "", nil
			small, err := json.Marshal(r)
			if err != nil {
				return err
			}
			remaining -= len(full) - len(small)
			if remaining <= ledgerLimit {
				break
			}
		}
		b, err = json.Marshal(st)
		if err != nil {
			return err
		}
		if len(b) > ledgerLimit {
			// JSON escaping and many tool outputs can exceed the projection
			// budget even when each visible field fits individually. Keep
			// the active approval, operation identities and the authoritative
			// journal. Only redundant progress details may be discarded.
			for i := range st.Items {
				r := &st.Items[i]
				if r.Status != "running" {
					continue
				}
				r.Text, r.ReasoningContent = "", ""
				for j := range r.Tools {
					tool := &r.Tools[j]
					if tool.Approval == nil {
						tool.Output, tool.Arguments, tool.View = "", "", nil
					}
				}
			}
			b, err = json.Marshal(st)
			if err != nil {
				return err
			}
			if len(b) > ledgerLimit {
				return ErrLimit
			}
		}
	}
	path, err := s.path(st.SessionID)
	if err != nil {
		return err
	}
	if purge {
		if err := purgeProjectionBackups(path); err != nil {
			return err
		}
	} else if err := snapshotProjection(st.SessionID, path); err != nil {
		return err
	}
	if err = storage.ReplaceDurable(path, b); err != nil {
		if errors.Is(err, storage.ErrDirectorySync) {
			delete(s.cache, st.SessionID)
			delete(s.checkpoint, st.SessionID)
		}
		return err
	}
	s.cache[st.SessionID] = st
	s.checkpoint[st.SessionID] = time.Now()
	return nil
}

func (s *Store) path(id string) (string, error) {
	if path := s.paths[id]; path != "" {
		return path, nil
	}
	path := filepath.Join(s.dir, id+".json")
	var err error
	if s.resolver != nil {
		path, err = s.resolver(id)
		if err != nil {
			return "", err
		}
	}
	s.paths[id] = path
	return path, nil
}

func (s *Store) load(id string) (*state, error) {
	if s.closed {
		return nil, errors.New("turn store closed")
	}
	if !storage.ValidID(id) {
		return nil, ErrNotFound
	}
	if st := s.cache[id]; st != nil {
		return st, nil
	}
	path, err := s.path(id)
	if err != nil {
		return nil, err
	}
	b, err := ReadProjection(id, path)
	if errors.Is(err, os.ErrNotExist) {
		if s.resolver != nil {
			return nil, errors.New("runtime turn projection is missing")
		}
		st := &state{Version: 1, SessionID: id, Items: []record{}}
		s.cache[id] = st
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st, changed, err := decodeState(id, b)
	if err != nil {
		return nil, err
	}
	if changed {
		if err = s.save(st); err != nil {
			return nil, err
		}
	} else {
		s.cache[id] = st
	}
	return st, nil
}
func digest(content, mode string) string {
	b := sha256.Sum256([]byte(mode + "\x00" + content))
	return hex.EncodeToString(b[:])
}
func (s *Store) Enqueue(id, rid, content, mode string) (Turn, bool, error) {
	return s.EnqueueWithOptions(id, rid, content, mode, "", "", nil)
}
func (s *Store) EnqueueWithOptions(id, rid, content, mode, model, thinking string, images []media.Image) (Turn, bool, error) {
	return s.EnqueueWithOrigin(id, rid, content, mode, model, thinking, images, TurnOrigin{})
}
func (s *Store) EnqueueWithOrigin(id, rid, content, mode, model, thinking string, images []media.Image, origin TurnOrigin) (Turn, bool, error) {
	return s.enqueue(id, rid, content, mode, model, thinking, images, origin, "")
}

// ResumeCheckpoint atomically appends a confirmed continuation and releases
// the queue. A crash cannot leave a half-admitted continuation or race a new
// message that arrived after the recovery card was rendered.
func (s *Store) ResumeCheckpoint(id, rid, previous, content, model, thinking string) (Turn, bool, error) {
	return s.enqueue(id, rid, content, "auto", model, thinking, nil, TurnOrigin{}, previous)
}

// RecoveryRoot accepts only the uninterrupted suffix belonging to one app
// request. A queued message or another batch always takes precedence.
func RecoveryRoot(items []Turn) (Turn, bool) {
	return recoveryRoot(len(items), func(i int) Turn { return items[i] })
}

// RecoverySource checks complete, adjacent interrupted batches, including any
// supplements. A matching recovery ID alone does not prove that the original
// checkpoint still belongs to this conversation's unfinished work.
func (s *Store) RecoverySource(id string, chain []string) (Turn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil || len(chain) == 0 {
		return Turn{}, false
	}
	end := len(st.Items)
	var source Turn
	for i := len(chain) - 1; i >= 0; i-- {
		root, ok := recoveryRoot(end, func(j int) Turn { return st.Items[j].Turn })
		if !ok || root.ID != chain[i] {
			return Turn{}, false
		}
		source = root
		end = root.Sequence - 1
	}
	return source, true
}

func recoveryRoot(n int, at func(int) Turn) (Turn, bool) {
	if n == 0 {
		return Turn{}, false
	}
	last := at(n - 1)
	id := last.BatchID
	if id == "" {
		id = last.ID
	}
	for i := n - 1; i >= 0; i-- {
		item := at(i)
		if item.Origin.Kind != "" || item.ID == "" {
			break
		}
		if item.ID == id {
			if (item.BatchID != "" && item.BatchID != id) || (item.Status != "failed" && item.Status != "interrupted") {
				break
			}
			for j := i + 1; j < n; j++ {
				child := at(j)
				if child.Status == "supplement" && child.SupplementID != "" {
					continue
				}
				if child.Status != item.Status || child.StartIndex != item.StartIndex || child.EndIndex != item.EndIndex {
					return Turn{}, false
				}
			}
			return item, true
		}
		if item.BatchID != id {
			break
		}
	}
	return Turn{}, false
}

func (s *Store) enqueue(id, rid, content, mode, model, thinking string, images []media.Image, origin TurnOrigin, previous string) (Turn, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !storage.ValidID(rid) || strings.TrimSpace(content) == "" && len(images) == 0 || len(content) > 64<<10 || !validOptions(model, thinking, images) || !validOrigin(origin) {
		return Turn{}, false, ErrConflict
	}
	st, err := s.load(id)
	if err != nil {
		return Turn{}, false, err
	}
	hash := optionsDigest(content, mode, model, thinking, images, origin)
	existing, err := s.lookupSubmission(st, rid, hash, content, images)
	if !errors.Is(err, ErrNotFound) {
		return existing, err == nil, err
	}
	pending := 0
	for _, r := range st.Items {
		if r.Status == "queued" {
			pending++
		}
	}
	archived, err := s.archived(id)
	if err != nil {
		return Turn{}, false, err
	}
	if pending >= 8 {
		return Turn{}, false, ErrLimit
	}
	if previous != "" {
		root, ok := recoveryRoot(len(st.Items), func(i int) Turn { return st.Items[i].Turn })
		if !st.Paused || !ok || root.ID != previous {
			return Turn{}, false, ErrConflict
		}
	}
	next := clone(st)
	if err := s.archiveSettled(next, archived); err != nil {
		return Turn{}, false, err
	}
	if len(next.Items) >= 2048 {
		return Turn{}, false, ErrLimit
	}
	if previous != "" {
		next.Paused = false
	}
	turn := Turn{ID: rid, Sequence: len(next.Items) + 1, Content: content, Mode: mode, Status: "queued", CreatedAt: time.Now().UTC(), Model: model, Thinking: thinking, Images: append([]media.Image(nil), images...), Origin: origin}
	if model != "" || thinking != "" || len(images) > 0 {
		next.Version = max(next.Version, 2)
	}
	if origin.Kind != "" {
		next.Version = max(next.Version, 5)
		if origin.BindingVersion != 0 {
			next.Version = max(next.Version, 7)
		}
	}
	next.Items = append(next.Items, record{Turn: turn, Digest: hash})
	// Retain request digests for the entire bounded ledger; compact only payloads.
	for i := 0; i < len(next.Items)-32; i++ {
		if next.Items[i].Status != "queued" && next.Items[i].Status != "running" && next.Items[i].Status != "supplement" {
			next.Items[i].Content = ""
			next.Items[i].Text = ""
			next.Items[i].ReasoningContent = ""
			next.Items[i].Tools = nil
		}
	}
	if err = s.save(next); err != nil {
		return Turn{}, false, err
	}
	return cloneTurn(turn), false, nil
}

// FindSubmission checks an existing request without admitting new work.
func (s *Store) FindSubmission(id, rid, content, mode, model, thinking string, images []media.Image, origin TurnOrigin) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return Turn{}, err
	}
	return s.lookupSubmission(st, rid, optionsDigest(content, mode, model, thinking, images, origin), content, images)
}

func (s *Store) lookupSubmission(st *state, rid, hash, content string, images []media.Image) (Turn, error) {
	for _, r := range st.Items {
		if r.ID == rid {
			if r.Digest != hash {
				return Turn{}, ErrConflict
			}
			return cloneTurn(r.Turn), nil
		}
	}
	archived, err := s.archived(st.SessionID)
	if err != nil {
		return Turn{}, err
	}
	r, ok := archived[rid]
	if !ok {
		return Turn{}, ErrNotFound
	}
	if r.Digest != hash {
		return Turn{}, ErrConflict
	}
	turn := cloneTurn(r.Turn)
	turn.Content, turn.Images = content, append([]media.Image(nil), images...)
	return turn, nil
}

// LastModel reports the model this session last ran a turn with. Paths that do
// not originate from a client request — proactive care, compaction summaries —
// have no model in hand and used to fall back to the startup configuration, so a
// person who switched models kept getting the old one for anything the server
// generated on its own. An empty result means the session never recorded one.
func (s *Store) LastModel(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return ""
	}
	for i := len(st.Items) - 1; i >= 0; i-- {
		if t := st.Items[i]; t.Status == "completed" && t.Model != "" {
			return t.Model
		}
	}
	return ""
}

func (s *Store) List(id string) ([]Turn, bool, error) {
	return s.list(id, false)
}

// TaskWindow includes the parent of a batch split by the display boundary.
// A long chain of supplements must not hide the actual execution or its files.
func (s *Store) TaskWindow(id string) ([]Turn, error) {
	items, _, err := s.list(id, true)
	return items, err
}

func (s *Store) list(id string, includeParent bool) ([]Turn, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return nil, false, err
	}
	out := []Turn{}
	start := max(0, len(st.Items)-32)
	if includeParent && start > 0 {
		first := st.Items[start]
		if batch := first.BatchID; batch != "" && batch != first.ID {
			for i := start - 1; i >= 0; i-- {
				if st.Items[i].ID == batch {
					out = append(out, cloneTurn(st.Items[i].Turn))
					break
				}
			}
		}
	}
	for _, r := range st.Items[start:] {
		t := cloneTurn(r.Turn)
		out = append(out, t)
	}
	return out, st.Paused, nil
}

// TurnsByPrefix returns every turn whose ID equals prefix or starts with "prefix-",
// across the whole bounded ledger rather than the on-screen window. Recovery attempt
// counting used the 32-turn window, so supplements could push an earlier attempt out
// of view and make the next retry reuse an existing request ID.
func (s *Store) TurnsByPrefix(id, prefix string) ([]Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return nil, err
	}
	out := []Turn{}
	for _, r := range st.Items {
		if r.ID == prefix || strings.HasPrefix(r.ID, prefix+"-") {
			out = append(out, cloneTurn(r.Turn))
		}
	}
	return out, nil
}

// LatestBatch returns every turn of the newest batch, oldest first.
//
// List bounds itself to the transcript window a screen can show. Recovery must not
// read that window: a long turn collects supplements after its root, so once it has
// enough of them the window starts past the root and the batch looks like a pile of
// children with no beginning. This returns the batch itself instead.
func (s *Store) LatestBatch(id string) ([]Turn, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return nil, false, err
	}
	if len(st.Items) == 0 {
		return nil, st.Paused, nil
	}
	last := st.Items[len(st.Items)-1]
	batch := last.BatchID
	if batch == "" {
		batch = last.ID
	}
	start := len(st.Items) - 1
	for start > 0 {
		item := st.Items[start-1]
		if item.ID != batch && item.BatchID != batch {
			break
		}
		start--
	}
	out := make([]Turn, 0, len(st.Items)-start)
	for _, r := range st.Items[start:] {
		out = append(out, cloneTurn(r.Turn))
	}
	return out, st.Paused, nil
}
func (s *Store) HasQueued(id string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return false, false, err
	}
	for _, r := range st.Items {
		if r.Status == "queued" {
			return true, st.Paused, nil
		}
	}
	return false, st.Paused, nil
}
func (s *Store) Pause(id string, paused bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	if st.Paused == paused {
		return nil
	}
	next := clone(st)
	next.Paused = paused
	next.WaitingCapacity = false
	return s.save(next)
}

// Get returns one recorded turn without mutating the ledger.
func (s *Store) Get(id, rid string) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return Turn{}, err
	}
	for _, r := range st.Items {
		if r.ID == rid {
			return cloneTurn(r.Turn), nil
		}
	}
	archived, err := s.archived(id)
	if err != nil {
		return Turn{}, err
	}
	if r, ok := archived[rid]; ok {
		return r.Turn, nil
	}
	return Turn{}, ErrNotFound
}

// Remove drops one turn from the ledger. It refuses while the turn is running,
// because the worker still owns that record.
func (s *Store) Remove(id, rid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	kept := next.Items[:0]
	found := false
	for _, r := range next.Items {
		if r.ID != rid {
			kept = append(kept, r)
			continue
		}
		if r.Status == "running" {
			return ErrConflict
		}
		found = true
	}
	if !found {
		return ErrNotFound
	}
	next.Items = kept
	for i := range next.Items {
		next.Items[i].Sequence = i + 1
	}
	return s.saveProjection(next, true)
}

// Delete removes a whole session ledger, used when its conversation is deleted.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, id)
	delete(s.archives, id)
	path, pathErr := s.path(id)
	if pathErr != nil {
		return pathErr
	}
	delete(s.paths, id)
	delete(s.checkpoint, id)
	if s.archiveRoot == "" {
		if err := os.RemoveAll(s.archiveDir(id)); err != nil {
			return err
		}
	}
	if err := purgeProjectionBackups(path); err != nil {
		return err
	}
	err := os.Remove(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		return storage.SyncDir(filepath.Dir(path))
	}
	return nil
}

// Forget drops only in-memory state after a runtime generation switch. The
// selected generation owns physical cleanup.
func (s *Store) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, id)
	delete(s.archives, id)
	delete(s.paths, id)
	delete(s.checkpoint, id)
}

func (s *Store) Withdraw(id, rid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	for i := range next.Items {
		r := &next.Items[i]
		if r.ID == rid {
			if r.Status == "withdrawn" {
				return nil
			}
			if r.Status != "queued" {
				return ErrConflict
			}
			r.Status = "withdrawn"
			return s.save(next)
		}
	}
	return ErrNotFound
}

// MarkSupplement records that a queued request was accepted into the turn that was
// already running. The record is kept instead of deleted so that a retry with the
// same request id still matches its digest, the words the user typed survive a
// restart, and a refused handoff can put the request back in the queue. It stops
// being queued, so it never runs as a turn of its own.
func (s *Store) MarkSupplement(id, rid string) (Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return Turn{}, err
	}
	next := clone(st)
	for i := range next.Items {
		r := &next.Items[i]
		if r.ID != rid {
			continue
		}
		switch r.Status {
		case "supplement":
			return cloneTurn(r.Turn), nil
		case "queued":
			r.Status = "supplement"
			next.Version = max(next.Version, 7)
			r.SupplementID = probe.SupplementMessageID(id, rid)
			for _, parent := range next.Items {
				if parent.Status == "running" {
					r.BatchID = parent.BatchID
					break
				}
			}
			if err = s.save(next); err != nil {
				return Turn{}, err
			}
			return cloneTurn(r.Turn), nil
		default:
			return Turn{}, ErrConflict
		}
	}
	return Turn{}, ErrNotFound
}

// UnmarkSupplement returns an accepted supplement to the queue. It is the undo for
// a handoff the running turn refused after the record was already written, which
// is why the record is written first and the runtime told second.
func (s *Store) UnmarkSupplement(id, rid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	for i := range next.Items {
		r := &next.Items[i]
		if r.ID != rid {
			continue
		}
		if r.Status != "supplement" {
			return ErrConflict
		}
		r.Status = "queued"
		r.BatchID, r.SupplementID = "", ""
		return s.save(next)
	}
	return ErrNotFound
}

func (s *Store) Begin(id string, start int, merge func(Turn) bool) ([]Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if st.Paused {
		return nil, nil
	}
	next := clone(st)
	out := []Turn{}
	size, imageCount := 0, 0
	mode := ""
	for i := range next.Items {
		r := &next.Items[i]
		if r.Status != "queued" {
			continue
		}
		if len(out) > 0 && (len(out) >= 4 || size+len(r.Content) > 64<<10 || r.Mode != mode || r.Model != out[0].Model || r.Thinking != out[0].Thinking || !sameOrigin(r.Origin, out[0].Origin) || imageCount+len(r.Images) > 3 || !merge(cloneTurn(r.Turn)) || !merge(cloneTurn(out[0]))) {
			break
		}
		if len(out) == 0 {
			mode = r.Mode
		}
		r.Status = "running"
		r.StartIndex = start
		r.BatchID = r.ID
		if len(out) > 0 {
			r.BatchID = out[0].ID
		}
		out = append(out, cloneTurn(r.Turn))
		size += len(r.Content)
		imageCount += len(r.Images)
	}
	if len(out) == 0 {
		return nil, nil
	}
	next.WaitingCapacity = false
	if err = s.save(next); err != nil {
		return nil, err
	}
	return out, nil
}
func (s *Store) Progress(id, batch, text string, tools []ToolEvent) error {
	return s.ProgressWithReasoning(id, batch, text, "", TurnStats{}, tools)
}

// V3 adds display reasoning to the durable progress without treating it as an
// answer, tool output or write authority. V1/V2 ledgers remain readable in place.
//
// Stats rides along because a long turn should show what it has cost so far, not
// only once it is over.
func (s *Store) ProgressWithReasoning(id, batch, text, reasoning string, stats TurnStats, tools []ToolEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(text) > 4<<20 || len(reasoning) > 1<<20 {
		return ErrLimit
	}
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	if reasoning != "" || len(text) > 64<<10 {
		next.Version = max(next.Version, 3)
	}
	if !stats.isZero() {
		next.Version = max(next.Version, 6)
	}
	for _, tool := range tools {
		if tool.View != nil || tool.Status != "" || tool.ElapsedMS != nil || tool.Approval != nil {
			next.Version = max(next.Version, 4)
			break
		}
	}
	for i := range next.Items {
		r := &next.Items[i]
		if r.ID == batch && r.Status == "running" {
			r.Text = text
			r.ReasoningContent = reasoning
			r.Stats = stats
			r.Tools = append([]ToolEvent(nil), tools...)
			if time.Since(s.checkpoint[id]) >= time.Second {
				return s.save(next)
			}
			s.cache[id] = next
			return nil
		}
	}
	return ErrConflict
}
func (s *Store) Finish(id, batch, status, text, message string, end int, tools []ToolEvent) error {
	return s.FinishWithReasoning(id, batch, status, text, "", message, end, TurnStats{}, tools)
}

func (s *Store) FinishWithReasoning(id, batch, status, text, reasoning, message string, end int, stats TurnStats, tools []ToolEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fullText := text
	// A large reply can be read by transcript indices. A truncated copy
	// would make channel reconciliation send an incomplete answer.
	if len(text) > 4<<20 {
		text = ""
	}
	if len(reasoning) > 1<<20 {
		return ErrLimit
	}
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	if reasoning != "" || len(text) > 64<<10 {
		next.Version = max(next.Version, 3)
	}
	if !stats.isZero() {
		next.Version = max(next.Version, 6)
	}
	for _, tool := range tools {
		if tool.View != nil || tool.Status != "" || tool.ElapsedMS != nil || tool.Approval != nil {
			next.Version = max(next.Version, 4)
			break
		}
	}
	for i := range next.Items {
		r := &next.Items[i]
		if r.BatchID == batch && r.Status == "running" {
			r.Status = status
			r.EndIndex = end
			r.Error = message
			if r.ID == batch {
				r.Text = text
				if status == "completed" && r.Origin.Kind == "channel" {
					r.ChannelReplyDigest = digest(fullText, "channel-reply")
				}
				r.ReasoningContent = reasoning
				r.Stats = stats
				r.Tools = append([]ToolEvent(nil), tools...)
			}
		}
	}
	if status != "completed" {
		next.Paused = true
	}
	return s.save(next)
}

// InterruptRunning is the worker's last settlement path after an unexpected
// failure. Leave unknown external outcomes in the run log without retrying.
func (s *Store) InterruptRunning(id, message string, end int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	next.Paused = true
	for i := range next.Items {
		item := &next.Items[i]
		if item.Status != "running" {
			continue
		}
		item.Status, item.Error, item.EndIndex = "interrupted", message, end
		for j := range item.Tools {
			tool := &item.Tools[j]
			if tool.Status == "running" || tool.Approval != nil {
				tool.Approval = nil
				tool.Status = "unfinished"
				tool.Error = "运行中断，请核对作业结果"
			}
		}
	}
	if err := s.save(next); !errors.Is(err, ErrLimit) {
		return err
	}
	for i := range next.Items {
		item := &next.Items[i]
		if item.Status == "interrupted" {
			item.Text, item.ReasoningContent, item.Tools = "", "", nil
		}
	}
	return s.save(next)
}
func (s *Store) Reset(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	next.Paused = false
	next.WaitingCapacity = false
	for i := range next.Items {
		r := &next.Items[i]
		r.Status = "withdrawn"
		r.SupplementID = ""
		r.Content = ""
		r.Text = ""
		r.ReasoningContent = ""
		r.Tools = nil
		r.Error = ""
		r.BatchID = ""
		r.StartIndex = 0
		r.EndIndex = 0
	}
	return s.saveProjection(next, true)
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
