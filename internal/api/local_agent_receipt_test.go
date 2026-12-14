package api

import (
	"testing"
	"time"

	"chat-agent/internal/localagent"
)

// A queued task can be canceled twice: the second call must not undo the first, and
// no inflight entry may survive for a task that never ran.
func TestLocalAgentCancelQueuedRemovesInflightAndIdempotent(t *testing.T) {
	server := localAgentServer()
	scope := localTaskScope{SessionID: "chat_cancel", RoleID: "companion", RequestID: "req_cancel"}
	task := scope.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_cancel_queued", Kind: "exec", Action: "render"})
	mustEnqueue(t, server.localQueue, task, "dev-box", time.Minute)

	if !server.localQueue.cancel(task.OperationID, "user stopped") {
		t.Fatal("first cancel did not find the queued task")
	}
	server.localQueue.mu.Lock()
	_, inflight := server.localQueue.inflight[task.OperationID]
	status := server.localQueue.operations[task.OperationID].Status
	server.localQueue.mu.Unlock()
	if inflight {
		t.Fatal("a canceled task is still registered inflight")
	}
	if status != "canceled" {
		t.Fatalf("status = %q, want canceled", status)
	}

	server.localQueue.cancel(task.OperationID, "user stopped again")
	server.localQueue.mu.Lock()
	status = server.localQueue.operations[task.OperationID].Status
	server.localQueue.mu.Unlock()
	if status != "canceled" {
		t.Fatalf("second cancel walked the state back to %q", status)
	}
}

// A receipt that arrives after a restart reconciles an interrupted task. Its retention
// has to be extended like a normal completion, or the row is pruned as soon as the
// old window closes.
func TestLocalAgentCompleteInterruptedExtendsRetainUntil(t *testing.T) {
	q := newLocalQueue()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_interrupted", SessionID: "chat_i", RoleID: "companion", RequestID: "req_i", Kind: "exec", Action: "render"}
	digest := localTaskDigest(task)
	claimed := time.Now().UTC().Add(-48 * time.Hour)
	q.mu.Lock()
	q.operations[task.OperationID] = localOperationView{
		OperationID: task.OperationID, DeviceID: "dev-box", RequestSHA: digest,
		Kind: task.Kind, Status: "interrupted", CreatedAt: claimed.Add(-time.Hour),
		ClaimedAt: &claimed, RetainUntil: time.Now().UTC().Add(time.Minute),
	}
	q.tasks[task.OperationID] = task
	q.mu.Unlock()

	receipt := localagent.Receipt{
		Protocol: localagent.Protocol, OperationID: task.OperationID,
		RequestSHA256: digest, Status: "completed", CompletedAt: time.Now().UTC(),
	}
	item, active, reconciled, err := q.complete("dev-box", receipt)
	if err != nil {
		t.Fatalf("late receipt was refused: %v", err)
	}
	if item != nil || active || !reconciled {
		t.Fatalf("complete = item %v active %v reconciled %v, want a reconciliation", item, active, reconciled)
	}
	q.mu.Lock()
	view := q.operations[task.OperationID]
	q.mu.Unlock()
	if view.Status != "completed" {
		t.Fatalf("status = %q, want completed", view.Status)
	}
	if !view.RetainUntil.After(time.Now().UTC().Add(6 * 24 * time.Hour)) {
		t.Fatalf("RetainUntil was not extended: %v", view.RetainUntil)
	}
}

// The same reconciliation receipt may be delivered twice. The second is not a new
// reconciliation, so recovery must not be asked to read the turn again.
func TestLocalAgentCompleteDuplicateDoesNotRetriggerRecovery(t *testing.T) {
	q := newLocalQueue()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_dup", SessionID: "chat_d", RoleID: "companion", RequestID: "req_d", Kind: "exec", Action: "render"}
	digest := localTaskDigest(task)
	claimed := time.Now().UTC().Add(-time.Hour)
	q.mu.Lock()
	q.operations[task.OperationID] = localOperationView{
		OperationID: task.OperationID, DeviceID: "dev-box", RequestSHA: digest,
		Kind: task.Kind, Status: "interrupted", CreatedAt: claimed, ClaimedAt: &claimed,
		RetainUntil: time.Now().UTC().Add(time.Hour),
	}
	q.tasks[task.OperationID] = task
	q.mu.Unlock()
	receipt := localagent.Receipt{
		Protocol: localagent.Protocol, OperationID: task.OperationID,
		RequestSHA256: digest, Status: "completed", CompletedAt: time.Now().UTC(),
	}
	if _, _, reconciled, err := q.complete("dev-box", receipt); err != nil || !reconciled {
		t.Fatalf("first reconciliation = reconciled %v err %v", reconciled, err)
	}
	_, _, reconciled, err := q.complete("dev-box", receipt)
	if err != nil {
		t.Fatalf("duplicate receipt: %v", err)
	}
	if reconciled {
		t.Fatal("a duplicate receipt asked recovery to run again")
	}
}

// A waiting channel that is already full (it can hold an expiry notice) must not make
// the HTTP handler block: the receipt is recorded first either way.
func TestLocalAgentCompleteNonBlockingWhenWaitingChannelFull(t *testing.T) {
	server := localAgentServer()
	scope := localTaskScope{SessionID: "chat_full", RoleID: "companion", RequestID: "req_full"}
	task := scope.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_full", Kind: "exec", Action: "render"})
	item := mustEnqueue(t, server.localQueue, task, "dev-box", time.Minute)
	if claimed := server.localQueue.claim("dev-box", []string{"exec"}, []string{"render"}); claimed == nil {
		t.Fatal("task was not claimed")
	}
	item.waiting <- localagent.Receipt{Protocol: localagent.Protocol, OperationID: task.OperationID, Status: "failed"}

	done := make(chan struct{})
	go func() {
		_, _, _, _ = server.localQueue.complete("dev-box", localagent.Receipt{
			Protocol: localagent.Protocol, OperationID: task.OperationID,
			RequestSHA256: localTaskDigest(task), Status: "completed",
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("complete blocked on a full waiting channel")
	}
	server.localQueue.mu.Lock()
	status := server.localQueue.operations[task.OperationID].Status
	server.localQueue.mu.Unlock()
	if status != "completed" {
		t.Fatalf("status = %q, want the receipt recorded", status)
	}
}

// A task canceled while the endpoint was offline is already terminal. A late report
// for it must close cleanly instead of being answered with a conflict that invites
// the endpoint to retry.
func TestLocalAgentLateReceiptForCanceledOperationIsAccepted(t *testing.T) {
	q := newLocalQueue()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_late_cancel", SessionID: "chat_lc", RoleID: "companion", RequestID: "req_lc", Kind: "exec", Action: "render"}
	digest := localTaskDigest(task)
	claimed := time.Now().UTC().Add(-time.Hour)
	q.mu.Lock()
	q.operations[task.OperationID] = localOperationView{
		OperationID: task.OperationID, DeviceID: "dev-box", RequestSHA: digest,
		Kind: task.Kind, Status: "canceled", CreatedAt: claimed, ClaimedAt: &claimed,
		RetainUntil: time.Now().UTC().Add(time.Hour),
	}
	q.tasks[task.OperationID] = task
	q.mu.Unlock()

	item, active, reconciled, err := q.complete("dev-box", localagent.Receipt{
		Protocol: localagent.Protocol, OperationID: task.OperationID, RequestSHA256: digest,
		Status: "completed", CompletedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("late receipt for a canceled task was refused: %v", err)
	}
	if item != nil || active || reconciled {
		t.Fatalf("late receipt = item %v active %v reconciled %v", item, active, reconciled)
	}
	q.mu.Lock()
	view := q.operations[task.OperationID]
	q.mu.Unlock()
	if view.Status != "canceled" {
		t.Fatalf("status = %q, want the canceled verdict kept", view.Status)
	}
}
