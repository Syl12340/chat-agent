package probe

import (
	"context"
	"strings"
	"testing"
)

// A workspace job that ends in timed_out used to be rejected as an unreadable
// receipt by both observers: the single-job monitor retried three times and
// reported "暂时无法读取", and the group turned the same read into unavailable.
func TestReceiptObserversTreatTimedOutAsTerminal(t *testing.T) {
	fastReceiptTick(t)
	reads := 0
	read := func(context.Context) (string, error) {
		reads++
		return `{"operation_id":"job","status":"timed_out","exit_code":124}`, nil
	}
	value, err := testMonitor(t.Context()).observe(`{"operation_id":"job","status":"running"}`, func() bool { return false }, read)
	if err != nil {
		t.Fatalf("single observe: %v", err)
	}
	if reads != 1 || !strings.Contains(value, `"timed_out"`) {
		t.Fatalf("single timed_out: reads=%d value=%q", reads, value)
	}

	reads = 0
	g := receiptGroup{watchedReceiptFor("job", read, `{"operation_id":"job","status":"running"}`)}
	changed, err := g.waitAny(t.Context(), func() bool { return false }, &receiptSweep{})
	if err != nil {
		t.Fatalf("group waitAny: %v", err)
	}
	if changed == nil || changed.Status != "timed_out" || reads != 1 {
		t.Fatalf("group timed_out: changed=%+v reads=%d", changed, reads)
	}
}

func TestReceiptStatusTableAcceptsWorkspaceFinalStates(t *testing.T) {
	for _, status := range []string{"timed_out", "partial", "failed", "completed", "succeeded", "canceled", "outcome_unknown"} {
		raw := `{"operation_id":"job","status":"` + status + `"}`
		if _, valid := validReceiptHeader(raw, "job"); !valid {
			t.Errorf("validReceiptHeader rejected %q", status)
		}
		got, pending := readReceipt(raw, "job")
		if pending || got != status {
			t.Errorf("readReceipt(%q) = %q, pending=%v", status, got, pending)
		}
		if receiptPending(status) {
			t.Errorf("receiptPending(%q) = true", status)
		}
	}
	for _, status := range []string{"", "bogus", "TIMED_OUT"} {
		raw := `{"operation_id":"job","status":"` + status + `"}`
		if _, valid := validReceiptHeader(raw, "job"); valid {
			t.Errorf("validReceiptHeader accepted %q", status)
		}
		if got, pending := readReceipt(raw, "job"); pending || got != "" {
			t.Errorf("readReceipt(%q) = %q, pending=%v", status, got, pending)
		}
	}
	if !receiptPending("running") || !receiptPending("queued") {
		t.Fatal("pending statuses must stay pending")
	}
}
