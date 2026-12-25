package probe

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastReceiptTick(t *testing.T) {
	t.Helper()
	old := receiptMonitorTick
	receiptMonitorTick = 10 * time.Millisecond
	t.Cleanup(func() { receiptMonitorTick = old })
}

func testMonitor(parent context.Context) receiptMonitor {
	return receiptMonitor{
		parent: parent,
		point:  Checkpoint{Step: 1, PendingOperationID: "job", WaitingTool: "workspace_shell"},
		mark:   func(Checkpoint) {},
		park: func(c context.Context, p Checkpoint, watch func(context.Context) error) error {
			return watch(c)
		},
	}
}

// A running job that only changes updated_at or stdout_bytes is still the same waiting
// job. Waking the model for a heartbeat burns a whole step for nothing.
func TestReceiptMonitorIgnoresHeartbeatOnlyJSONChanges(t *testing.T) {
	fastReceiptTick(t)
	start := `{"operation_id":"job","status":"running","updated_at":"1","stdout_bytes":8}`
	reads := 0
	value, err := testMonitor(t.Context()).observe(start, func() bool { return false }, func(context.Context) (string, error) {
		reads++
		switch reads {
		case 1:
			return `{"operation_id":"job","status":"running","updated_at":"1","stdout_bytes":8}`, nil
		case 2:
			return `{"operation_id":"job","status":"running","updated_at":"2","stdout_bytes":8}`, nil
		}
		return `{"operation_id":"job","status":"completed","updated_at":"9","stdout_bytes":8}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reads != 3 {
		t.Fatalf("reads = %d, want 3: a heartbeat woke the model", reads)
	}
	if !strings.Contains(value, "completed") {
		t.Fatalf("value = %q, want the completed receipt", value)
	}
}

// wake() is a hint that something happened elsewhere, not a receipt. Before handing
// control back the monitor has to read once more, or the model is given the state from
// before the wake.
func TestReceiptMonitorWakeRefreshesLatestValue(t *testing.T) {
	fastReceiptTick(t)
	start := `{"operation_id":"job","status":"running"}`
	latest := `{"operation_id":"job","status":"running","stdout_bytes":42}`
	var waking atomic.Bool
	go func() {
		time.Sleep(40 * time.Millisecond)
		waking.Store(true)
	}()
	reads := 0
	value, err := testMonitor(t.Context()).observe(start, func() bool { return waking.Load() }, func(context.Context) (string, error) {
		reads++
		return latest, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reads == 0 {
		t.Fatal("wake returned without reading the latest receipt")
	}
	if !strings.Contains(value, "stdout_bytes") {
		t.Fatalf("value = %q, want the fresh receipt read after wake", value)
	}
}

// A missing park or mark callback returns the value safely instead of panicking.
func TestReceiptMonitorNilGuards(t *testing.T) {
	value := `{"operation_id":"job","status":"running"}`
	noRead := func(context.Context) (string, error) {
		t.Fatal("read called with a nil guard")
		return "", nil
	}
	if got, err := (receiptMonitor{point: Checkpoint{PendingOperationID: "job"}}).observe(value, func() bool { return false }, noRead); got != value || err != nil {
		t.Fatalf("nil park = %q, %v", got, err)
	}
	noMark := receiptMonitor{
		point: Checkpoint{PendingOperationID: "job"},
		park:  func(context.Context, Checkpoint, func(context.Context) error) error { return nil },
	}
	if got, err := noMark.observe(value, func() bool { return false }, noRead); got != value || err != nil {
		t.Fatalf("nil mark = %q, %v", got, err)
	}
	var zero receiptMonitor
	if got, err := zero.observe(value, nil, nil); got != value || err != nil {
		t.Fatalf("zero monitor = %q, %v", got, err)
	}
}

// A job that never changes must not poll forever: the wait is bounded and the boundary
// is reported as an error so the caller checks by another route.
func TestReceiptMonitorWaitIsBounded(t *testing.T) {
	fastReceiptTick(t)
	value := `{"operation_id":"job","status":"running"}`
	m := testMonitor(context.Background())
	m.maxWait = 60 * time.Millisecond
	start := time.Now()
	got, err := m.observe(value, func() bool { return false }, func(context.Context) (string, error) {
		return value, nil
	})
	if err == nil {
		t.Fatalf("unbounded wait returned quietly: %q", got)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("wait bound held the turn for %s", elapsed)
	}
}

func TestReceiptMonitorDeadlineSurvivesBlockedRead(t *testing.T) {
	fastReceiptTick(t)
	m := testMonitor(t.Context())
	m.maxWait = 80 * time.Millisecond
	blocked := make(chan struct{})
	defer close(blocked)
	start := time.Now()
	_, err := m.observe(`{"operation_id":"job","status":"running"}`, func() bool { return false }, func(context.Context) (string, error) {
		select {
		case <-blocked:
		case <-time.After(time.Second):
		}
		return "", nil
	})
	if err != context.DeadlineExceeded || time.Since(start) > 650*time.Millisecond {
		t.Fatalf("read outlived wait budget: %v after %s", err, time.Since(start))
	}
}

// The comparator ignores key order and timing fields, and notices real transitions.
func TestReceiptChangedSignificantly(t *testing.T) {
	base := `{"operation_id":"job","status":"running","updated_at":"1"}`
	if receiptChangedSignificantly(base, `{"updated_at":"2","status":"running","operation_id":"job"}`) {
		t.Fatal("heartbeat or key order counted as a state change")
	}
	if !receiptChangedSignificantly(base, `{"operation_id":"job","status":"completed"}`) {
		t.Fatal("a status transition was missed")
	}
	if !sameReceiptForWait(base, `{"updated_at":"2","status":"running","operation_id":"job"}`) {
		t.Fatal("a timestamp or key order prevented parking")
	}
	if sameReceiptForWait(base, `{"operation_id":"job","status":"running","stdout":"new result"}`) {
		t.Fatal("new output was mistaken for a heartbeat")
	}
	if !receiptChangedSignificantly(base, `{"operation_id":"job","status":"running","interactive":true}`) {
		t.Fatal("an interactive turn was missed")
	}
	if !receiptChangedSignificantly(base, `{"operation_id":"job","status":"running","exit_code":1}`) {
		t.Fatal("an exit code was missed")
	}
	if receiptChangedSignificantly(base, base) {
		t.Fatal("identical receipts counted as a change")
	}
	if receiptChangedSignificantly(base, "not json") {
		t.Fatal("a malformed receipt is a failed read, not a state change")
	}
}
