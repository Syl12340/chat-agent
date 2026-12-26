package hypercall

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/storage"
)

var errPayload = errors.New("invalid or oversized projected payload")

type Scope struct {
	InstanceID string `json:"instance_id"`
	SessionID  string `json:"session_id"`
	RoleID     string `json:"role_id"`
}

type Approval struct {
	Scope     Scope  `json:"scope"`
	RequestID string `json:"request_id"`
	Digest    string `json:"request_sha256"`
	Action    string `json:"action"`
}

type AuditRecord struct {
	At        time.Time `json:"at"`
	Scope     Scope     `json:"scope"`
	RequestID string    `json:"request_id"`
	Opcode    Opcode    `json:"opcode"`
	Status    string    `json:"status"`
	Code      string    `json:"error_code,omitempty"`
	Action    string    `json:"action,omitempty"`
	Digest    string    `json:"request_sha256"`
}

type Options struct {
	Permit  func(context.Context, Scope, Opcode) bool
	Audit   func(AuditRecord) error
	Status  func(context.Context, Scope) (any, error)
	Logs    map[string]func(context.Context, int) (any, error)
	Views   map[string]func(context.Context, Scope, int, int) (any, error)
	Actions map[string]func(context.Context, Scope, string) (any, error)
	// VerifyApproval must consume an exact host-issued single-use approval.
	// It is never called from the guest protocol.
	VerifyApproval func(context.Context, Approval) error
	// Receipts, when set, persists consumed approvals so a replayed action is
	// refused even after a process restart. Nil keeps only the in-memory
	// 15-minute receipt cache.
	Receipts ReceiptStore
}

// ReceiptStore persists the "this approval was consumed" fact outside the
// process. The host adapts it to its durable store (SQLite receipts).
type ReceiptStore interface {
	HasConsumed(ctx context.Context, actionID string) (bool, error)
	MarkConsumed(ctx context.Context, actionID, payloadHash, note string) error
}

type entry struct {
	request   Request
	reply     Response
	expires   time.Time
	settledAt time.Time
}

// Broker is bound to an instance by the trusted launcher. Guest data does not
// participate in choosing the session, role, policy or maintenance action argv.
type Broker struct {
	scope    Scope
	options  Options
	mu       sync.Mutex
	records  map[string]*entry
	window   time.Time
	calls    int
	lifetime context.Context
	revoke   context.CancelFunc
}

func New(scope Scope, options Options) (*Broker, error) {
	if !storage.ValidID(scope.InstanceID) || !storage.ValidID(scope.SessionID) || !storage.ValidID(scope.RoleID) ||
		options.Permit == nil || options.Audit == nil {
		return nil, errors.New("hypercall broker needs a host-bound scope, policy and audit sink")
	}
	options.Logs = maps.Clone(options.Logs)
	options.Views = maps.Clone(options.Views)
	options.Actions = maps.Clone(options.Actions)
	lifetime, revoke := context.WithCancel(context.Background())
	return &Broker{scope: scope, options: options, records: map[string]*entry{}, lifetime: lifetime, revoke: revoke}, nil
}

// Revoke closes admission for the instance and cancels any admitted host action.
func (b *Broker) Revoke() { b.revoke() }

func (b *Broker) ServeConn(ctx context.Context, conn net.Conn) error {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	var request Request
	if err := readFrame(conn, MaxRequest, &request); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return writeFrame(conn, MaxReply, b.handle(callCtx, request))
}

func (b *Broker) audit(request Request, reply Response) error {
	return b.options.Audit(AuditRecord{At: time.Now().UTC(), Scope: b.scope, RequestID: request.ID,
		Opcode: request.Opcode, Status: reply.Status, Code: reply.Code, Digest: reply.Digest, Action: request.Action})
}

func (b *Broker) handle(ctx context.Context, request Request) Response {
	reply := Response{ID: request.ID, Status: "denied", Code: "INVALID_REQUEST"}
	if !storage.ValidID(request.ID) || request.Opcode < HostStatus || request.Opcode > NetEgress ||
		len(request.Reason) > 512 || (request.Opcode == HostAction && !storage.ValidID(request.Action)) ||
		(request.Opcode != HostAction && request.Action != "") {
		return reply
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return reply
	}
	reply.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	if b.lifetime.Err() != nil {
		reply.Code = "INSTANCE_REVOKED"
		return reply
	}
	b.mu.Lock()
	now := time.Now()
	if now.Sub(b.window) >= time.Minute {
		b.window, b.calls = now, 0
	}
	b.calls++
	if b.calls > 60 {
		b.mu.Unlock()
		reply.Code = "RATE_LIMIT"
		return reply
	}
	b.mu.Unlock()
	if !b.options.Permit(ctx, b.scope, request.Opcode) {
		reply.Code = "CAPABILITY_DENIED"
		return b.audited(request, reply)
	}
	// Only actions carry a replay cache. Read-only calls are cheap and must
	// re-check the current policy if a guest later reuses a request id.
	if request.Opcode == HostAction {
		b.mu.Lock()
		if prior := b.records[request.ID]; prior != nil {
			cached := prior.reply
			if cached.Status == "awaiting_approval" && !now.Before(prior.expires) {
				cached.Status, cached.Code = "denied", "APPROVAL_EXPIRED"
			}
			b.mu.Unlock()
			if cached.Digest != reply.Digest {
				reply.Code = "REQUEST_ID_CONFLICT"
				return b.audited(request, reply)
			}
			return cached
		}
		if b.options.Receipts != nil {
			// The in-memory cache is empty (fresh process or evicted entry):
			// ask the durable ledger whether this action was already approved
			// and executed. A consumed action is a replay, never new work.
			consumed, receiptErr := b.options.Receipts.HasConsumed(ctx, request.ID)
			if receiptErr != nil {
				b.mu.Unlock()
				reply.Status, reply.Code = "error", "RECEIPT_UNAVAILABLE"
				return b.audited(request, reply)
			}
			if consumed {
				b.mu.Unlock()
				reply.Status, reply.Code = "denied", "ACTION_ALREADY_CONSUMED"
				return b.audited(request, reply)
			}
		}
		if b.options.Actions[request.Action] == nil || b.options.VerifyApproval == nil ||
			(len(request.Params) != 0 && string(request.Params) != "{}") || strings.TrimSpace(request.Reason) == "" {
			b.mu.Unlock()
			reply.Code = "ACTION_DENIED"
			return b.audited(request, reply)
		}
		if len(b.records) >= 256 {
			for id, rec := range b.records {
				if (rec.reply.Status == "awaiting_approval" && !now.Before(rec.expires)) ||
					(!rec.settledAt.IsZero() && now.Sub(rec.settledAt) >= 15*time.Minute) {
					delete(b.records, id)
				}
			}
		}
		if len(b.records) >= 256 {
			b.mu.Unlock()
			reply.Code = "RECEIPT_LIMIT"
			return b.audited(request, reply)
		}
		reply.Status, reply.Code = "awaiting_approval", ""
		if err := b.audit(request, reply); err != nil {
			b.mu.Unlock()
			reply.Status, reply.Code = "error", "AUDIT_UNAVAILABLE"
			return reply
		}
		b.records[request.ID] = &entry{request: request, reply: reply, expires: now.Add(10 * time.Minute)}
		b.mu.Unlock()
		return reply
	}
	return b.read(ctx, request, reply)
}

func (b *Broker) read(ctx context.Context, request Request, reply Response) Response {
	var value any
	var err error
	reply.Code = "CAPABILITY_UNAVAILABLE"
	switch request.Opcode {
	case HostStatus:
		if b.options.Status == nil || (len(request.Params) != 0 && string(request.Params) != "{}") {
			return b.audited(request, reply)
		}
		value, err = b.options.Status(ctx, b.scope)
	case HostLogs:
		var params struct {
			Unit  string `json:"unit"`
			Lines int    `json:"lines"`
		}
		if decode(request.Params, &params) != nil || params.Lines < 1 || params.Lines > 500 || b.options.Logs[params.Unit] == nil {
			return b.audited(request, reply)
		}
		value, err = b.options.Logs[params.Unit](ctx, params.Lines)
	case DataQuery:
		var params struct {
			View   string `json:"view"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if decode(request.Params, &params) != nil || params.Offset < 0 || params.Offset > 100000 ||
			params.Limit < 1 || params.Limit > 100 || b.options.Views[params.View] == nil {
			return b.audited(request, reply)
		}
		value, err = b.options.Views[params.View](ctx, b.scope, params.Offset, params.Limit)
	default:
		return b.audited(request, reply)
	}
	return b.audited(request, finish(reply, value, err))
}

func (b *Broker) audited(request Request, reply Response) Response {
	if err := b.audit(request, reply); err != nil {
		reply.Status, reply.Code, reply.Data = "error", "AUDIT_UNAVAILABLE", nil
	}
	return reply
}

func (b *Broker) Scope() Scope { return b.scope }

func finish(reply Response, value any, err error) Response {
	reply.Status, reply.Code = "ok", ""
	if err == nil {
		reply.Data, err = project(value)
	}
	if err != nil {
		reply.Status, reply.Code, reply.Data = "error", "BACKEND_ERROR", nil
	}
	return reply
}

// Approve is a host-only API. A guest cannot send approval over the wire.
func (b *Broker) Approve(ctx context.Context, approval Approval) (res Response, err error) {
	b.mu.Lock()
	item := b.records[approval.RequestID]
	if ctx.Err() != nil || b.lifetime.Err() != nil || approval.Scope != b.scope || item == nil ||
		item.reply.Digest != approval.Digest || item.request.Action != approval.Action ||
		item.reply.Status != "awaiting_approval" || !time.Now().Before(item.expires) {
		b.mu.Unlock()
		return Response{}, errors.New("approval does not match an awaiting operation")
	}
	// CAS into "verifying" while releasing the mutex before external I/O.
	item.reply.Status = "verifying"
	request := item.request
	next := item.reply
	next.Status = "executing"
	b.mu.Unlock()

	if b.options.Receipts != nil {
		// Re-check under the durable ledger: another process (or a previous
		// life of this one) may already have consumed this approval.
		consumed, receiptErr := b.options.Receipts.HasConsumed(ctx, approval.RequestID)
		if receiptErr != nil || consumed {
			b.mu.Lock()
			if item.reply.Status == "verifying" {
				item.reply.Status = "awaiting_approval"
			}
			b.mu.Unlock()
			if receiptErr != nil {
				return Response{}, receiptErr
			}
			return Response{}, errors.New("approval was already consumed")
		}
	}

	defer func() {
		if r := recover(); r != nil {
			b.mu.Lock()
			if item.reply.Status == "verifying" {
				item.reply.Status = "awaiting_approval"
				b.mu.Unlock()
				res = Response{}
				err = fmt.Errorf("approval callback panicked: %v", r)
				return
			}
			item.reply = Response{
				ID:     approval.RequestID,
				Status: "error",
				Code:   "OUTCOME_UNKNOWN",
				Digest: approval.Digest,
			}
			item.settledAt = time.Now()
			res = item.reply
			b.mu.Unlock()
			err = nil
		}
	}()

	var preErr error
	if !b.options.Permit(ctx, b.scope, HostAction) {
		preErr = errors.New("host action permission was revoked")
	} else if verifyErr := b.options.VerifyApproval(ctx, approval); verifyErr != nil {
		preErr = verifyErr
	} else if auditErr := b.audit(request, next); auditErr != nil {
		preErr = auditErr
	}
	if preErr != nil {
		b.mu.Lock()
		if item.reply.Status == "verifying" {
			item.reply.Status = "awaiting_approval"
		}
		b.mu.Unlock()
		return Response{}, preErr
	}

	b.mu.Lock()
	item.reply = next
	b.mu.Unlock()
	if b.options.Receipts != nil {
		// The approval is single-use: record that it was consumed as soon as
		// it is verified and admitted, before the action starts running.
		if markErr := b.options.Receipts.MarkConsumed(ctx, approval.RequestID, approval.Digest, request.Action); markErr != nil {
			log.Printf("hypercall: could not persist consumed approval %s: %v", approval.RequestID, markErr)
		}
	}

	actionCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(b.lifetime, cancel)
	defer stop()
	if b.lifetime.Err() != nil {
		cancel()
	}
	if actionCtx.Err() != nil {
		next.Status, next.Code = "denied", "ACTION_CANCELED"
	} else {
		value, actionErr := b.options.Actions[request.Action](actionCtx, b.scope, approval.RequestID)
		next = finish(next, value, actionErr)
		if next.Status == "error" {
			next.Code = "OUTCOME_UNKNOWN"
		}
	}
	if auditErr := b.audit(request, next); auditErr != nil {
		next.Status, next.Code, next.Data = "error", "OUTCOME_UNKNOWN", nil
	}
	b.mu.Lock()
	item.reply = next
	item.settledAt = time.Now()
	b.mu.Unlock()
	return next, nil
}
