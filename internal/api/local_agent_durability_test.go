package api

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"chat-agent/internal/localagent"
)

func localDurabilityTask() localagent.Task {
	return localagent.Task{Protocol: localagent.Protocol, OperationID: "op_durable", SessionID: "chat", RoleID: "companion", Kind: "exec", Action: "render"}
}

func TestLocalAgentKeepOutstandingAcrossRollover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.json")
	q := newLocalQueue(path)
	task := localDurabilityTask()
	mustEnqueue(t, q, task, "dev-box", time.Hour)
	if q.claim("dev-box", nil, nil) == nil {
		t.Fatal("claim")
	}
	for i := range localOperationKeep {
		id := fmt.Sprintf("op_history_%d", i)
		now := time.Now().UTC().Add(time.Duration(i) * time.Millisecond)
		q.operations[id] = localOperationView{OperationID: id, DeviceID: "dev-box", Status: "completed", CreatedAt: now, CompletedAt: &now}
	}
	if err := q.saveLocked(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		q = newLocalQueue(path)
		if q.operations[task.OperationID].Status != "interrupted" || q.claim("dev-box", nil, nil) != nil {
			t.Fatal("lost or replayed an outstanding job")
		}
	}
	receipt := localagent.Receipt{Protocol: localagent.Protocol, OperationID: task.OperationID, RequestSHA256: localTaskDigest(task), Status: "completed"}
	if _, _, reconciled, err := q.complete("dev-box", receipt); err != nil || !reconciled {
		t.Fatalf("late receipt: reconciled=%v err=%v", reconciled, err)
	}
	if newLocalQueue(path).operations[task.OperationID].Status != "completed" {
		t.Fatal("lost reconciled result on next restart")
	}
}

func TestLocalAgentDamagedIndexNeverSilentlyResets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations.json")
	task := localDurabilityTask()
	damage := func() {
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	damage()
	if _, err := newLocalQueue(path).enqueue(task, "dev-box", time.Hour); err == nil {
		t.Fatal("unrecoverable index allowed dispatch")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "{" {
		t.Fatalf("unrecoverable index overwritten: %q %v", raw, err)
	}
	path = filepath.Join(t.TempDir(), "operations.json")
	q := newLocalQueue(path)
	mustEnqueue(t, q, task, "dev-box", time.Hour)
	damage()
	q = newLocalQueue(path)
	backups, _ := filepath.Glob(path + ".corrupt.*")
	if len(backups) != 1 || q.operations[task.OperationID].Status != "interrupted" || q.claim("dev-box", nil, nil) != nil {
		t.Fatal("damaged primary not isolated and restored safely")
	}
	if err := q.forgetSession(task.SessionID); err != nil {
		t.Fatal(err)
	}
	damage()
	if restored := newLocalQueue(path); restored.loadErr != nil || len(restored.operations) != 0 {
		t.Fatal("restored a deleted operation")
	}
}

// A receipt the host could not write must not be confirmed: memory stays inflight, the
// waiter hears nothing, and the same receipt still succeeds once storage recovers.
func TestLocalAgentCompleteRefusesToConfirmWhenTheWriteFails(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state", "operations.json")
	q := newLocalQueue(statePath)
	task := localDurabilityTask()
	item := mustEnqueue(t, q, task, "dev-box", time.Minute)
	if q.claim("dev-box", nil, nil) == nil {
		t.Fatal("task was not claimed")
	}
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	q.statePath = filepath.Join(blocker, "operations.json")
	receipt := localagent.Receipt{Protocol: localagent.Protocol, OperationID: task.OperationID, RequestSHA256: localTaskDigest(task), Status: "completed"}
	got, active, reconciled, err := q.complete("dev-box", receipt)
	if err == nil {
		t.Fatal("a receipt that could not be written was confirmed")
	}
	if got != nil || active || reconciled {
		t.Fatalf("failed write reported item=%v active=%v reconciled=%v", got, active, reconciled)
	}
	view, _ := q.scopedOperation(task.OperationID, "chat", "companion")
	if view.Status == "completed" {
		t.Fatal("memory shows a state that never reached disk")
	}
	if len(item.waiting) != 0 {
		t.Fatal("the waiter was told the operation succeeded")
	}
	// Storage recovers: the very same receipt can be submitted again.
	q.statePath = statePath
	if _, active, _, err := q.complete("dev-box", receipt); err != nil || !active {
		t.Fatalf("retry after storage recovered: active=%v err=%v", active, err)
	}
	if v, _ := q.scopedOperation(task.OperationID, "chat", "companion"); v.Status != "completed" {
		t.Fatalf("status after the retry = %q", v.Status)
	}
	if len(item.waiting) != 1 {
		t.Fatalf("waiting receipts = %d, want 1", len(item.waiting))
	}
	if onDisk := newLocalQueue(statePath); onDisk.operations[task.OperationID].Status != "completed" {
		t.Fatalf("restart reads %q", onDisk.operations[task.OperationID].Status)
	}
}

// The same rule for cancellation: a cancel that could not be stored must not look
// accepted, nor tell the waiter it was canceled.
func TestLocalAgentCancelRefusesWhenTheWriteFails(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state", "operations.json")
	q := newLocalQueue(statePath)
	task := localDurabilityTask()
	item := mustEnqueue(t, q, task, "dev-box", time.Minute)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	q.statePath = filepath.Join(blocker, "operations.json")
	if q.cancel(task.OperationID, "user stopped") {
		t.Fatal("cancel was confirmed although it could not be written")
	}
	if len(item.waiting) != 0 {
		t.Fatal("the waiter was told the task was canceled")
	}
	q.mu.Lock()
	view := q.operations[task.OperationID]
	queued := false
	for _, candidate := range q.pending["dev-box"] {
		if candidate == item {
			queued = true
		}
	}
	q.mu.Unlock()
	if view.Status != "queued" || !queued {
		t.Fatalf("after the failed cancel: status=%q stillQueued=%v", view.Status, queued)
	}
	// Storage recovers: retrying the cancel works and only then notifies the waiter.
	q.statePath = statePath
	if !q.cancel(task.OperationID, "user stopped") {
		t.Fatal("retry of the cancel failed")
	}
	if v, _ := q.scopedOperation(task.OperationID, "chat", "companion"); v.Status != "canceled" {
		t.Fatalf("status after the retry = %q", v.Status)
	}
	if len(item.waiting) != 1 {
		t.Fatalf("waiting receipts = %d, want 1", len(item.waiting))
	}
}
