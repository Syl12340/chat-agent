package probe

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

const runningReceipt = `{"operation_id":"op_a","status":"running"}`

func watchedReceiptFor(id string, read func(context.Context) (string, error), digestValue string) watchedReceipt {
	return watchedReceipt{
		cursor:  ReceiptCursor{Tool: "local_job_status", OperationID: id, Status: "running"},
		digest:  sha256.Sum256([]byte(digestValue)),
		raw:     digestValue,
		reading: new(atomic.Bool),
		read:    read,
		monitor: receiptMonitor{
			parent: context.Background(),
			point:  Checkpoint{Step: 1, PendingOperationID: id, WaitingTool: "local_job_status"},
			limit:  200 * time.Millisecond,
		},
	}
}

// A reader that ignores its context used to hold the scheduler forever: the deferred
// cancel was followed by an unbounded Wait. Cancelling the round must return the turn
// to its caller within the drain grace, not whenever the slowest backend settles.
func TestReceiptGroupWaitAnyUnblocksOnStuckReadWhenCanceled(t *testing.T) {
	stuck := make(chan struct{})
	t.Cleanup(func() { close(stuck) })
	g := receiptGroup{
		watchedReceiptFor("op_stuck", func(context.Context) (string, error) { <-stuck; return "", nil }, runningReceipt),
		watchedReceiptFor("op_ok", func(context.Context) (string, error) {
			return `{"operation_id":"op_ok","status":"running"}`, nil
		}, `{"operation_id":"op_ok","status":"running"}`),
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	changed, err := g.waitAny(ctx, func() bool { return false }, make([]int, len(g)))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if changed != nil {
		t.Fatalf("changed = %+v, want none", changed)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("waitAny held the scheduler for %s", elapsed)
	}
}

// A cancelled read used to be turned into a "unavailable" state change, which woke
// the model as if the job had moved. Cancellation is not a job state.
func TestReceiptGroupRefreshDoesNotMaskCancelAsUnavailable(t *testing.T) {
	r := watchedReceiptFor("op_cancel", func(c context.Context) (string, error) {
		<-c.Done()
		return "", c.Err()
	}, runningReceipt)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	changed, err := r.refresh(ctx)
	if err == nil {
		t.Fatal("a canceled read was reported as a state change")
	}
	if changed != nil {
		t.Fatalf("changed = %+v, want none", changed)
	}
}

// One transient read failure must not wake the model. Three in a row is taken as the
// job being unreachable and is reported explicitly.
func TestReceiptGroupRefreshTransientErrorRequiresThreshold(t *testing.T) {
	attempts := 0
	g := receiptGroup{watchedReceiptFor("op_flaky", func(context.Context) (string, error) {
		attempts++
		return "", errors.New("temporary read failure")
	}, runningReceipt)}
	failures := make([]int, len(g))
	for round := 1; round <= receiptRefreshFailures; round++ {
		changed, err := g.waitAny(context.Background(), func() bool { return false }, failures)
		if err != nil {
			t.Fatalf("round %d: unexpected error %v", round, err)
		}
		if round < receiptRefreshFailures {
			if changed != nil {
				t.Fatalf("round %d: a single failure woke the model with %+v", round, changed)
			}
			continue
		}
		if changed == nil || changed.Status != "unavailable" {
			t.Fatalf("round %d: changed = %+v, want an explicit unavailable state", round, changed)
		}
	}
	if attempts != receiptRefreshFailures {
		t.Fatalf("read attempts = %d, want %d", attempts, receiptRefreshFailures)
	}
}

// park is called with the collected group; an empty slice used to index g[0] blind.
func TestReceiptGroupParkEmptySliceSafe(t *testing.T) {
	var empty receiptGroup
	changed, err := empty.park(context.Background(), func() bool { return false })
	if changed != nil || err != nil {
		t.Fatalf("empty park = %+v, %v", changed, err)
	}
}
