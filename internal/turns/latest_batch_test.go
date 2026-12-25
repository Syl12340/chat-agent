package turns

import (
	"fmt"
	"testing"
)

// A long turn collects supplements after its root. Once it has collected enough of
// them the transcript window a screen reads starts past the root, so anything that
// judges recovery from that window sees children with no beginning.
func TestLatestBatchKeepsItsRootOutsideTheDisplayWindow(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const session = "batch_session"
	if err := store.Reset(session); err != nil {
		t.Fatal(err)
	}
	const root = "root-request"
	if _, _, err := store.Enqueue(session, root, "开始长任务", "auto"); err != nil {
		t.Fatal(err)
	}
	batch, err := store.Begin(session, 0, func(Turn) bool { return true })
	if err != nil || len(batch) != 1 || batch[0].ID != root {
		t.Fatalf("begin = %+v, %v", batch, err)
	}
	for i := 0; i < 32; i++ {
		rid := fmt.Sprintf("supplement-%02d", i)
		if _, _, err := store.Enqueue(session, rid, "补充", "auto"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.MarkSupplement(session, rid); err != nil {
			t.Fatalf("mark supplement %d: %v", i, err)
		}
	}
	if err := store.InterruptRunning(session, "模拟中断", 0); err != nil {
		t.Fatal(err)
	}

	window, _, err := store.List(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != 32 {
		t.Fatalf("display window = %d turns, want the 32 it is bounded to", len(window))
	}
	for _, item := range window {
		if item.ID == root {
			t.Fatal("this test needs the root to fall outside the display window")
		}
	}
	if _, ok := RecoveryRoot(window); ok {
		t.Fatal("the display window must not look recoverable: it has no root")
	}
	tasks, err := store.TaskWindow(session)
	if err != nil || len(tasks) != 33 || tasks[0].ID != root {
		t.Fatalf("root missing from task overview: rows=%d err=%v", len(tasks), err)
	}

	stored, _, err := store.LatestBatch(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 33 {
		t.Fatalf("latest batch = %d turns, want the root and its 32 supplements", len(stored))
	}
	found, ok := RecoveryRoot(stored)
	if !ok || found.ID != root || found.Status != "interrupted" {
		t.Fatalf("recovery root = %+v ok=%v, want the interrupted root", found, ok)
	}
}

// The newest batch alone is returned: an older finished turn must not be offered
// as something to resume.
func TestLatestBatchIgnoresEarlierBatches(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const session = "batch_older"
	if err := store.Reset(session); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Enqueue(session, "older", "旧任务", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin(session, 0, func(Turn) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(session, "older", "completed", "完成", "", 1, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Enqueue(session, "newer", "新任务", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin(session, 0, func(Turn) bool { return true }); err != nil {
		t.Fatal(err)
	}

	batch, _, err := store.LatestBatch(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch) != 1 || batch[0].ID != "newer" {
		t.Fatalf("latest batch = %+v, want only the newest turn", batch)
	}
}
