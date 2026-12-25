package probe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"chat-agent/internal/storage"
)

// Bounded by the persisted run-state budget. A large or mixed batch continues
// normally; it must never wait for a subset before dispatching other calls.
const MaxReceiptGroup = 16

// receiptRoundReads bounds how many watched jobs one waitAny round reads. A group
// larger than this is observed in rotation: every identity stays in the group and
// the starting point moves each round, so no job is silently dropped from coverage.
const receiptRoundReads = 16

// Each parked group has its own traversal. Interleaving sessions must not
// advance one another's cursor or reset another group's failure streaks.
type receiptSweep struct {
	next     int
	failures []int
}

const (
	// Three failed reads in a row is taken as the job being unreachable. One
	// transient failure must not wake the model with a made-up state.
	receiptRefreshFailures = 3
	// How long waitAny joins readers it has already canceled. A backend that ignores
	// its context must not hold the scheduler or its resident slot.
	receiptDrainGrace = 250 * time.Millisecond
)

type watchedReceipt struct {
	cursor            ReceiptCursor
	signature, digest [32]byte
	// raw is the receipt text the watch started from. Change detection compares
	// business state against it, not the whole JSON byte-for-byte (heartbeats tick).
	raw     string
	read    func(context.Context) (string, error)
	monitor receiptMonitor
	// reading is shared by every copy of this value: only one read for a job may be
	// outstanding at a time, so a backend ignoring its deadline cannot pile up.
	reading *atomic.Bool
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
		if !pending || !storage.ValidID(p.WaitingTool) {
			return
		}
		m.capture = nil
		*g = append(*g, watchedReceipt{
			cursor:    ReceiptCursor{Tool: p.WaitingTool, OperationID: p.PendingOperationID, Status: status, StdoutOffset: p.StdoutOffset, StderrOffset: p.StderrOffset},
			signature: sha256.Sum256([]byte(signature)), digest: sha256.Sum256([]byte(value)), read: read, monitor: m,
			raw: value, reading: new(atomic.Bool),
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
	next := make(receiptGroup, 0, len(current)+len(g))
	unchanged := true
	for i, r := range current {
		if next.find(r.cursor) != -1 || !pollPending(results[i]) || r.digest != sha256.Sum256([]byte(results[i].Output)) {
			return nil, false
		}
		idx := g.find(r.cursor)
		if idx < 0 || g[idx].signature != r.signature || !sameReceiptForWait(g[idx].raw, r.raw) {
			unchanged = false
		}
		next = append(next, r)
	}
	for _, old := range g {
		if _, ok := tools.byName[old.cursor.Tool]; !ok {
			continue
		}
		if next.find(old.cursor) < 0 {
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
	if readErr != nil {
		// A canceled round is not a failed job. Report the cancellation so the
		// caller stops, instead of waking the model with a made-up "unavailable".
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, readErr
	}
	if _, valid := validReceiptHeader(value, r.cursor.OperationID); !valid {
		return nil, errors.New("invalid receipt during status refresh")
	}
	if !receiptChangedSignificantly(r.raw, value) {
		return nil, nil
	}
	c := r.cursor
	if status, _ := readReceipt(value, c.OperationID); status != "" {
		c.Status = status
	} else {
		c.Status = "unavailable"
	}
	return &c, nil
}

// A step has one scheduler reservation, even when multiple endpoints are
// involved. Never modify settled tool messages or manufacture tool call IDs.
func (g receiptGroup) park(ctx context.Context, wake func() bool) (changed *ReceiptCursor, err error) {
	if len(g) == 0 {
		return nil, nil
	}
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
	if len(g) > receiptRoundReads {
		log.Printf("receipt group rotating at %d reads per round tool=%q operations=%d step=%d", receiptRoundReads, g[0].cursor.Tool, len(g), m.point.Step)
	}
	var sweep receiptSweep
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
					if err := r.monitor.authorized(c); err != nil {
						return err
					}
				}
			}
			var err error
			changed, err = g.waitAny(c, wake, &sweep)
			if err != nil || changed != nil || wake() {
				return err
			}
		}
	})
	return changed, err
}

// waitAny reads the next bounded set of jobs and reports the first change.
//
// A failed read is retried on the next round; three in a row is taken as the job
// being unreachable, which wakes the model with an explicit "unavailable" state. A
// valid read resets that counter even when nothing changed. A round has a budget, and
// readers it has already canceled are only briefly joined: one backend that ignores
// its deadline can delay only its own round, and never stacks readers behind it.
func (g receiptGroup) waitAny(ctx context.Context, wake func() bool, sweep *receiptSweep) (*ReceiptCursor, error) {
	if len(g) == 0 {
		return nil, nil
	}
	if len(sweep.failures) != len(g) {
		sweep.failures = make([]int, len(g))
		sweep.next = 0
	}
	failures := sweep.failures
	failRead := func(i int) *ReceiptCursor {
		failures[i]++
		if failures[i] < receiptRefreshFailures {
			return nil
		}
		c := g[i].cursor
		c.Status = "unavailable"
		return &c
	}
	round, cancel := context.WithCancel(ctx)
	type update struct {
		index  int
		cursor *ReceiptCursor
		err    error
	}
	limit := min(len(g), receiptRoundReads)
	results := make(chan update, limit)
	var reads sync.WaitGroup
	started := 0
	// Read at most receiptRoundReads jobs this round, starting where the previous
	// round stopped: a group of N jobs is covered every ceil(N/receiptRoundReads)
	// rounds instead of being cut down to a fixed subset.
	seed := sweep.next
	sweep.next = (seed + limit) % len(g)
	outstanding := make(map[int]bool, limit)
	var unavailable *ReceiptCursor
	for k := 0; k < limit; k++ {
		i := (seed + k) % len(g)
		r := g[i]
		if r.reading != nil && !r.reading.CompareAndSwap(false, true) {
			// Count a missed observation without starting a second blocked read.
			if c := failRead(i); c != nil {
				unavailable = c
			}
			continue
		}
		outstanding[i] = true
		started++
		reads.Go(func() {
			if r.reading != nil {
				defer r.reading.Store(false)
			}
			cursor, err := r.refresh(round)
			results <- update{i, cursor, err}
		})
	}
	defer func() {
		cancel()
		drained := make(chan struct{})
		go func() {
			reads.Wait()
			close(drained)
		}()
		select {
		case <-drained:
		case <-time.After(receiptDrainGrace):
			for i := range outstanding {
				r := g[i]
				log.Printf("receipt group reader still draining tool=%q operation=%q step=%d", r.cursor.Tool, r.cursor.OperationID, r.monitor.point.Step)
			}
		}
	}()
	if started == 0 || unavailable != nil {
		return unavailable, ctx.Err()
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	budget := time.NewTimer(g.roundBudget())
	defer budget.Stop()
	for left := started; left > 0; {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-budget.C:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			for i := range outstanding {
				if c := failRead(i); c != nil {
					unavailable = c
				}
			}
			return unavailable, nil
		case <-tick.C:
			if wake() {
				return nil, nil
			}
		case result := <-results:
			left--
			delete(outstanding, result.index)
			if result.err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if c := failRead(result.index); c != nil {
					return c, nil
				}
				continue
			}
			// A valid read, changed or not, ends the failure streak for this job.
			failures[result.index] = 0
			if result.cursor != nil {
				return result.cursor, result.err
			}
		}
	}
	return nil, nil
}

// roundBudget is the longest a round waits for its readers: the longest read deadline
// plus a little grace for the wake tick.
func (g receiptGroup) roundBudget() time.Duration {
	longest := time.Duration(0)
	for _, r := range g {
		d := r.monitor.limit
		if d <= 0 || d > 12*time.Second {
			d = 12 * time.Second
		}
		if d > longest {
			longest = d
		}
	}
	return longest + 50*time.Millisecond
}
