package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
)

func largeGroupReceipt(id string) string {
	return `{"operation_id":"` + id + `","status":"running"}`
}

// The group used to truncate at 16 in capture and abandon the whole wait in merge.
// Every job identity has to survive: a large batch is observed in rotation instead.
func TestReceiptGroupKeepsMoreThanSixteenWatchedJobs(t *testing.T) {
	var observed receiptGroup
	results := make([]ToolResult, 0, 20)
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("op_%02d", i)
		text := largeGroupReceipt(id)
		observed = append(observed, watchedReceiptFor(id, func(context.Context) (string, error) { return text, nil }, text))
		results = append(results, ToolResult{Output: text, Value: json.RawMessage(text)})
	}
	tools := &ToolSet{byName: map[string]registeredTool{"local_job_status": {}}}
	next, park := receiptGroup(nil).merge(observed, results, tools)
	if len(next) != 20 {
		t.Fatalf("first merge kept %d of 20 jobs", len(next))
	}
	if park {
		t.Fatal("the first observation round parked before a stable comparison")
	}
	settled, park := next.merge(observed, results, tools)
	if len(settled) != 20 || !park {
		t.Fatalf("a stable group of 20: kept=%d park=%v", len(settled), park)
	}
}

// waitAny reads at most receiptRoundReads jobs per round, but the starting point
// moves so the whole group is covered over consecutive rounds.
func TestReceiptGroupRotatesReadsAcrossMoreThanSixteenJobs(t *testing.T) {
	var counts [20]atomic.Int32
	g := make(receiptGroup, 0, 20)
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("op_rot_%02d", i)
		text := largeGroupReceipt(id)
		index := i
		g = append(g, watchedReceiptFor(id, func(context.Context) (string, error) {
			counts[index].Add(1)
			return text, nil
		}, text))
	}
	failures := make([]int, len(g))
	for round := 0; round < 2; round++ {
		changed, err := g.waitAny(context.Background(), func() bool { return false }, failures)
		if err != nil || changed != nil {
			t.Fatalf("round %d = %+v %v", round, changed, err)
		}
	}
	total := 0
	for i := range counts {
		got := int(counts[i].Load())
		if got == 0 {
			t.Fatalf("job %d was never read in two rounds; the rotation skipped it", i)
		}
		total += got
	}
	if total != 2*receiptRoundReads {
		t.Fatalf("two rounds read %d jobs, want %d (bounded per round)", total, 2*receiptRoundReads)
	}
}

// capture must register every pending receipt, not just the first MaxReceiptGroup.
func TestReceiptGroupCaptureKeepsMoreThanSixteen(t *testing.T) {
	var g receiptGroup
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("op_cap_%02d", i)
		text := largeGroupReceipt(id)
		m := receiptMonitor{point: Checkpoint{Step: 1, PendingOperationID: id, WaitingTool: "local_job_status"}, limit: 1}
		read := func(context.Context) (string, error) { return text, nil }
		g.capture("sig-"+id)(m, text, read)
	}
	if len(g) != 20 {
		t.Fatalf("capture registered %d of 20 pending receipts", len(g))
	}
}
