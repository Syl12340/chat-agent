package probe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/storage"
)

// Bounded by the persisted run-state budget. A large or mixed batch continues
// normally; it must never wait for a subset before dispatching other calls.
const MaxReceiptGroup = 16

type watchedReceipt struct {
	cursor            ReceiptCursor
	signature, digest [32]byte
	read              func(context.Context) (string, error)
	monitor           receiptMonitor
}

type receiptGroup []watchedReceipt

func receiptPoint(step int, call ToolCall, key string) Checkpoint {
	_, id, _ := strings.Cut(key, "\x00")
	var args struct {
		Out    *int `json:"stdout_offset"`
		Err    *int `json:"stderr_offset"`
		Offset int  `json:"offset"`
	}
	_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
	out, stderr := args.Offset, args.Offset
	if args.Out != nil {
		out = *args.Out
	}
	if args.Err != nil {
		stderr = *args.Err
	}
	return Checkpoint{State: CheckpointWaiting, Step: step, CallID: call.ID, WaitingTool: call.Function.Name,
		PendingOperationID: id, StdoutOffset: out, StderrOffset: stderr}
}

func readReceipt(value, id string) (string, bool) {
	var header struct {
		ID          string `json:"operation_id"`
		Status      string `json:"status"`
		Interactive bool   `json:"interactive"`
	}
	if json.Unmarshal([]byte(value), &header) != nil || !storage.ValidID(id) || header.ID != id || header.Interactive {
		return "", false
	}
	switch header.Status {
	case "queued", "running", "pending", "cancel_requested":
		return header.Status, true
	case "succeeded", "completed", "failed", "canceled", "rejected", "outcome_unknown", "interrupted":
		return header.Status, false
	}
	return "", false
}

// Only AwaitReceipt can contribute a reader, after normal validation,
// authorization and a real status read. Never retain a tool dispatcher.
func (g *receiptGroup) capture(signature string) func(receiptMonitor, string, func(context.Context) (string, error)) {
	return func(m receiptMonitor, value string, read func(context.Context) (string, error)) {
		p := m.point
		status, pending := readReceipt(value, p.PendingOperationID)
		if !pending || len(*g) >= MaxReceiptGroup || !storage.ValidID(p.WaitingTool) {
			return
		}
		m.capture = nil
		*g = append(*g, watchedReceipt{
			cursor:    ReceiptCursor{Tool: p.WaitingTool, OperationID: p.PendingOperationID, Status: status, StdoutOffset: p.StdoutOffset, StderrOffset: p.StderrOffset},
			signature: sha256.Sum256([]byte(signature)), digest: sha256.Sum256([]byte(value)), read: read, monitor: m,
		})
	}
}

func (g receiptGroup) find(c ReceiptCursor) int {
	for i, r := range g {
		if r.cursor.Tool == c.Tool && r.cursor.OperationID == c.OperationID {
			return i
		}
	}
	return -1
}

// Extend a contiguous sequence of pure reads. A new cursor, mixed action,
// progress, terminal result or failed query must first go back to the model.
func (g receiptGroup) merge(current receiptGroup, results []ToolResult, tools *ToolSet) (receiptGroup, bool) {
	if len(current) == 0 || len(current) != len(results) {
		return nil, false
	}
	next := make(receiptGroup, 0, MaxReceiptGroup)
	unchanged := true
	for i, r := range current {
		if next.find(r.cursor) != -1 || !pollPending(results[i]) || r.digest != sha256.Sum256([]byte(results[i].Output)) {
			return nil, false
		}
		idx := g.find(r.cursor)
		if idx < 0 || g[idx].signature != r.signature || g[idx].digest != r.digest {
			unchanged = false
		}
		next = append(next, r)
	}
	for _, old := range g {
		if _, ok := tools.byName[old.cursor.Tool]; !ok {
			continue
		}
		if next.find(old.cursor) < 0 {
			if len(next) == MaxReceiptGroup {
				return nil, false
			}
			next = append(next, old)
		}
	}
	return next, unchanged && len(next) > 1
}

func (r watchedReceipt) refresh(ctx context.Context) (changed *ReceiptCursor, err error) {
	defer func() {
		if v := recover(); v != nil {
			logToolPanic(r.cursor.Tool, r.cursor.OperationID, r.monitor.point.Step, "status refresh", v)
			changed, err = nil, errors.New("status reader stopped unexpectedly")
		}
	}()
	d := r.monitor.limit
	if d <= 0 || d > 12*time.Second {
		d = 12 * time.Second
	}
	// Keep the original tool's session and role values. Cancel sibling reads
	// when another receipt wakes this step, without canceling the jobs.
	child, cancel := context.WithTimeout(r.monitor.parent, d)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	value, readErr := r.read(child)
	if readErr == nil && sha256.Sum256([]byte(value)) == r.digest {
		return nil, nil
	}
	c := r.cursor
	c.Status = "unavailable"
	if readErr == nil {
		if status, _ := readReceipt(value, c.OperationID); status != "" {
			c.Status = status
		}
	}
	return &c, nil
}

// A step has one scheduler reservation, even when multiple endpoints are
// involved. Never modify settled tool messages or manufacture tool call IDs.
func (g receiptGroup) park(ctx context.Context, wake func() bool) (changed *ReceiptCursor, err error) {
	if wake() {
		return nil, nil
	}
	m := g[0].monitor
	defer func() {
		if v := recover(); v != nil {
			logToolPanic(m.point.WaitingTool, m.point.PendingOperationID, m.point.Step, "receipt wait", v)
			changed, err = nil, errors.New("receipt wait stopped unexpectedly")
		}
	}()
	point := m.point
	point.ReceiptStatus = g[0].cursor.Status
	for _, r := range g {
		point.PendingOperations = append(point.PendingOperations, r.cursor)
	}
	m.mark(point)
	err = m.park(ctx, point, func(c context.Context) error {
		ticker := time.NewTicker(650 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-c.Done():
				return c.Err()
			case <-ticker.C:
			}
			if wake() {
				return nil
			}
			if m.check != nil {
				if err := m.check(); err != nil {
					return err
				}
			}
			for _, r := range g {
				if r.monitor.authorized != nil {
					if err := r.monitor.authorized(r.monitor.parent); err != nil {
						return err
					}
				}
			}
			var err error
			changed, err = g.waitAny(c, wake)
			if err != nil || changed != nil || wake() {
				return err
			}
		}
	})
	return changed, err
}

func (g receiptGroup) waitAny(ctx context.Context, wake func() bool) (*ReceiptCursor, error) {
	round, cancel := context.WithCancel(ctx)
	var reads sync.WaitGroup
	defer func() { cancel(); reads.Wait() }()
	type update struct {
		cursor *ReceiptCursor
		err    error
	}
	results := make(chan update, len(g))
	for _, r := range g {
		reads.Go(func() {
			cursor, err := r.refresh(round)
			results <- update{cursor, err}
		})
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for left := len(g); left > 0; {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-tick.C:
			if wake() {
				return nil, nil
			}
		case result := <-results:
			left--
			if result.err != nil || result.cursor != nil {
				return result.cursor, result.err
			}
		}
	}
	return nil, nil
}
