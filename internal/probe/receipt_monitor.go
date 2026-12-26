package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync/atomic"
	"time"
)

type monitorKey struct{}
type receiptMonitor struct {
	parent context.Context
	point  Checkpoint
	limit  time.Duration
	// maxWait caps how long one job may keep a turn parked. Zero means the default
	// bound below; tests may set a shorter one.
	maxWait    time.Duration
	park       func(context.Context, Checkpoint, func(context.Context) error) error
	mark       func(Checkpoint)
	check      func() error
	authorized func(context.Context) error
	capture    func(receiptMonitor, string, func(context.Context) (string, error))
}

// receiptMonitorTick is how often a parked turn re-reads its job. A variable so tests
// can shrink it.
var receiptMonitorTick = 650 * time.Millisecond

// receiptMonitorMaxWait is the wall clock ceiling for one parked job. A running job
// that never changes must eventually hand control back for a check, not poll forever.
const receiptMonitorMaxWait = 24 * time.Hour

// receiptHeader is the part of a receipt that says what a job is doing, not what the
// clock says around it.
type receiptHeader struct {
	ID          string `json:"operation_id"`
	JobID       string `json:"job_id"`
	Status      string `json:"status"`
	Interactive bool   `json:"interactive"`
	Error       string `json:"error"`
	ExitCode    *int   `json:"exit_code"`
}

// identity is the handle a receipt refers to: workspace and local jobs use
// operation_id, image jobs keep job_id. Both are the same host-scoped id.
func (h receiptHeader) identity() string {
	if h.ID != "" {
		return h.ID
	}
	return h.JobID
}

// At admission, give newly available output to the model before parking.
// Once parked, normal log growth must not wake it on every line.
func sameReceiptForWait(previous, current string) bool {
	if previous == current {
		return true
	}
	var a, b map[string]json.RawMessage
	if json.Unmarshal([]byte(previous), &a) != nil || json.Unmarshal([]byte(current), &b) != nil || a == nil || b == nil {
		return false
	}
	for _, key := range []string{"updated_at", "heartbeat_at", "elapsed_ms", "stdout_bytes", "stderr_bytes"} {
		delete(a, key)
		delete(b, key)
	}
	return maps.EqualFunc(a, b, func(x, y json.RawMessage) bool { return bytes.Equal(x, y) })
}

// receiptChangedSignificantly tells a real state change from a heartbeat. A running
// job whose updated_at ticks or whose keys reorder is still the same waiting job. Only
// a new status, an interactive turn, a different operation, or an error or exit code
// appearing is worth waking the model for.
func receiptChangedSignificantly(prevRaw, currRaw string) bool {
	var prev, curr receiptHeader
	if json.Unmarshal([]byte(prevRaw), &prev) != nil {
		return true
	}
	if json.Unmarshal([]byte(currRaw), &curr) != nil {
		return false
	}
	if curr.identity() != prev.identity() || curr.Status != prev.Status || curr.Interactive != prev.Interactive {
		return true
	}
	if curr.Error != prev.Error {
		return true
	}
	if (curr.ExitCode == nil) != (prev.ExitCode == nil) {
		return true
	}
	return curr.ExitCode != nil && *curr.ExitCode != *prev.ExitCode
}

// validReceiptHeader reports whether raw is a well-formed receipt for the expected
// operation carrying a status the host knows. Failure accounting is only reset by a
// receipt that passes this: malformed JSON must not look like a healthy read.
func validReceiptHeader(raw, operationID string) (receiptHeader, bool) {
	var header receiptHeader
	if json.Unmarshal([]byte(raw), &header) != nil || header.identity() == "" || header.identity() != operationID {
		return header, false
	}
	if _, known := receiptStatusClass(header.Status); !known {
		return header, false
	}
	return header, true
}

// observe never calls a generic dispatcher. The registered tool supplies its
// own read-only closure. Each read keeps a deadline.
func (m receiptMonitor) observe(value string, wake func() bool, read func(context.Context) (string, error)) (string, error) {
	if m.park == nil || m.mark == nil || read == nil || wake == nil {
		return value, nil
	}
	var rec receiptHeader
	if json.Unmarshal([]byte(value), &rec) != nil || rec.identity() == "" || rec.identity() != m.point.PendingOperationID || rec.Interactive || wake() {
		return value, nil
	}
	if !receiptPending(rec.Status) {
		return value, nil
	}
	m.point.ReceiptStatus = rec.Status
	m.mark(m.point)
	wait := m.parent
	if wait == nil {
		wait = context.Background()
	}
	bound := m.maxWait
	if bound <= 0 {
		bound = receiptMonitorMaxWait
	}
	wait, cancelWait := context.WithTimeout(wait, bound)
	defer cancelWait()
	failures := 0
	unreachable := false
	// Only a read-only refresh may be detached. Keep one outstanding reader even
	// when the status backend ignores cancellation, and never publish late data.
	var reading atomic.Bool
	refresh := func(ctx context.Context) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !reading.CompareAndSwap(false, true) {
			return "", context.DeadlineExceeded
		}
		type result struct {
			value string
			err   error
		}
		done := make(chan result, 1)
		go func() {
			var r result
			defer func() {
				if p := recover(); p != nil {
					logToolPanic(m.point.WaitingTool, m.point.PendingOperationID, m.point.Step, "status refresh", p)
					r.err = errors.New("status reader stopped unexpectedly")
				}
				reading.Store(false)
				done <- r
			}()
			if r.err = ctx.Err(); r.err == nil {
				r.value, r.err = read(ctx)
			}
		}()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case r := <-done:
			return r.value, r.err
		}
	}
	err := m.park(wait, m.point, func(ctx context.Context) error {
		ticker := time.NewTicker(receiptMonitorTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
			// Authorization and the run check come before any read, including the one
			// after a wake: a revoked watcher must not make one extra call.
			if m.check != nil {
				if err := m.check(); err != nil {
					return err
				}
			}
			if m.authorized != nil {
				if err := m.authorized(ctx); err != nil {
					return err
				}
			}
			if wake() {
				// A wake signal is not a receipt: read once with a short deadline so
				// the caller is not handed the state from before the wake.
				freshCtx, cancelFresh := context.WithTimeout(ctx, 2*time.Second)
				fresh, freshErr := refresh(freshCtx)
				if _, valid := validReceiptHeader(fresh, m.point.PendingOperationID); freshErr == nil && valid {
					value = fresh
				}
				cancelFresh()
				return ctx.Err()
			}
			limit := m.limit
			if limit <= 0 || limit > 12*time.Second {
				limit = 12 * time.Second
			}
			child, cancelRead := context.WithTimeout(ctx, limit)
			current, readErr := refresh(child)
			cancelRead()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if readErr == nil {
				if _, valid := validReceiptHeader(current, m.point.PendingOperationID); valid {
					// Only a valid receipt resets the failure count. Garbage must not.
					failures = 0
					if receiptChangedSignificantly(value, current) {
						value = current
						return nil
					}
					continue
				}
			}
			// A failed or unreadable attempt is retried. Three in a row is an
			// unreachable job: report it with the last confirmed state instead of
			// returning the old receipt as if the job were still running.
			failures++
			if failures >= receiptRefreshFailures {
				unreachable = true
				return nil
			}
		}
	})
	if err != nil {
		return "", err
	}
	if unreachable {
		status, _ := readReceipt(value, m.point.PendingOperationID)
		if status == "" {
			status = "unknown"
		}
		return value, fmt.Errorf("作业状态暂时无法读取（最后确认：%s）；请稍后按原编号查询，不要重新提交", status)
	}
	return value, nil
}
