package probe

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Malformed JSON used to reset the failure counter before parsing, so garbage was
// retried until the wall-clock bound (~22 reads) instead of being reported after three.
func TestReceiptMonitorMalformedReceiptDoesNotResetFailures(t *testing.T) {
	fastReceiptTick(t)
	reads := 0
	m := testMonitor(t.Context())
	m.maxWait = 2 * time.Second
	if _, err := m.observe(`{"operation_id":"job","status":"running"}`, func() bool { return false }, func(context.Context) (string, error) {
		reads++
		return "{", nil
	}); err == nil {
		t.Fatal("malformed receipts ran until the wall clock bound without an error")
	}
	if reads > 6 {
		t.Fatalf("reads = %d, want about three before reporting the job unreachable", reads)
	}
}

// Three failed reads used to return the old "running" receipt with no error, which
// claimed the job was still running. The caller now gets the last confirmed state and
// an explicit unreachable message.
func TestReceiptMonitorReadErrorsReportUnavailableWithLastStatus(t *testing.T) {
	fastReceiptTick(t)
	reads := 0
	m := testMonitor(t.Context())
	_, err := m.observe(`{"operation_id":"job","status":"running"}`, func() bool { return false }, func(context.Context) (string, error) {
		reads++
		return "", errors.New("backend down")
	})
	if err == nil {
		t.Fatal("three failed reads still looked like the running job")
	}
	if !strings.Contains(err.Error(), "无法读取") || !strings.Contains(err.Error(), "running") {
		t.Fatalf("err = %v, want the unreachable message and last confirmed status", err)
	}
	if reads != receiptRefreshFailures {
		t.Fatalf("reads = %d, want %d", reads, receiptRefreshFailures)
	}
}

// A valid read with no change must reset that job's failure streak: err, ok, err, ok,
// err used to reach the threshold and report unavailable.
func TestReceiptGroupAlternatingFailureDoesNotAccumulate(t *testing.T) {
	attempts := 0
	raw := `{"operation_id":"op_alt","status":"running"}`
	g := receiptGroup{watchedReceiptFor("op_alt", func(context.Context) (string, error) {
		attempts++
		if attempts%2 == 1 {
			return "", errors.New("transient")
		}
		return raw, nil
	}, raw)}
	failures := &receiptSweep{}
	for round := 1; round <= 5; round++ {
		changed, err := g.waitAny(context.Background(), func() bool { return false }, failures)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if changed != nil {
			t.Fatalf("round %d reported %+v: a valid read must reset the failure streak", round, changed)
		}
	}
}

// updated_at ticking is a heartbeat, not a state change. The group used to compare the
// whole JSON and wake the model for it.
func TestReceiptGroupHeartbeatDoesNotWake(t *testing.T) {
	raw := `{"operation_id":"op_hb","status":"running","updated_at":"1"}`
	r := watchedReceiptFor("op_hb", func(context.Context) (string, error) {
		return `{"updated_at":"2","status":"running","operation_id":"op_hb"}`, nil
	}, raw)
	changed, err := r.refresh(context.Background())
	if err != nil || changed != nil {
		t.Fatalf("a heartbeat woke the group: %+v %v", changed, err)
	}
	done := watchedReceiptFor("op_hb", func(context.Context) (string, error) {
		return `{"operation_id":"op_hb","status":"completed"}`, nil
	}, raw)
	changed, err = done.refresh(context.Background())
	if err != nil || changed == nil || changed.Status != "completed" {
		t.Fatalf("a terminal transition was missed: %+v %v", changed, err)
	}
}

// A wake with a revoked watcher used to take the fresh-read branch before the
// authorization callback, making one extra read.
func TestReceiptMonitorAuthorizesBeforeWakeRefresh(t *testing.T) {
	fastReceiptTick(t)
	calls, reads := 0, 0
	m := testMonitor(t.Context())
	m.authorized = func(context.Context) error { return errors.New("revoked") }
	_, err := m.observe(`{"operation_id":"job","status":"running"}`, func() bool { calls++; return calls > 1 },
		func(context.Context) (string, error) {
			reads++
			return `{"operation_id":"job","status":"running"}`, nil
		})
	if err == nil {
		t.Fatal("a revoked watcher was allowed to continue")
	}
	if reads != 0 {
		t.Fatalf("a revoked watcher made %d extra read(s)", reads)
	}
}

// A reader that ignores its deadline used to hold the whole round until it returned
// (430ms in the review probe). The round now has a budget, and the same job is not
// read again while its previous read is still outstanding.
func TestReceiptGroupSlowReaderDoesNotBlockLaterRounds(t *testing.T) {
	stalled := make(chan struct{})
	var slowReads atomic.Int32
	slowRaw := `{"operation_id":"op_slow","status":"running"}`
	fastRaw := `{"operation_id":"op_fast","status":"running"}`
	slow := watchedReceiptFor("op_slow", func(context.Context) (string, error) {
		slowReads.Add(1)
		<-stalled
		return slowRaw, nil
	}, slowRaw)
	slow.monitor.limit = 10 * time.Millisecond
	fast := watchedReceiptFor("op_fast", func(context.Context) (string, error) { return fastRaw, nil }, fastRaw)
	fast.monitor.limit = 10 * time.Millisecond
	g := receiptGroup{slow, fast}
	failures := &receiptSweep{}
	start := time.Now()
	if changed, err := g.waitAny(context.Background(), func() bool { return false }, failures); err != nil || changed != nil {
		t.Fatalf("first round = %+v %v", changed, err)
	}
	if first := time.Since(start); first > 420*time.Millisecond {
		t.Fatalf("one slow reader held the round for %s", first)
	}
	start = time.Now()
	if changed, err := g.waitAny(context.Background(), func() bool { return false }, failures); err != nil || changed != nil {
		t.Fatalf("second round = %+v %v", changed, err)
	}
	if second := time.Since(start); second > 150*time.Millisecond {
		t.Fatalf("the stuck reader held the next round for %s", second)
	}
	if got := slowReads.Load(); got != 1 {
		t.Fatalf("the stuck job was read %d times; readers stacked behind it", got)
	}
	if c, err := g.waitAny(t.Context(), func() bool { return false }, failures); err != nil || c == nil || c.OperationID != "op_slow" || c.Status != "unavailable" {
		t.Fatalf("unresponsive status reader did not release the wait: %+v %v", c, err)
	}
	close(stalled)
}
