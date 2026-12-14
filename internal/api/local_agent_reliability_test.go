package api

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"chat-agent/internal/localagent"
)

// Deleting a conversation must take its tasks with it. The task index is keyed by
// operation, so nothing else removes them and a device could still collect work for
// a conversation the person already deleted.
func TestDeletedConversationLeavesNoClaimableTask(t *testing.T) {
	server := localAgentServer()
	gone := localTaskScope{SessionID: "chat_gone", RoleID: "companion", RequestID: "req_gone"}
	mustEnqueue(t, server.localQueue, gone.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_gone", Kind: "exec", Action: "render"}), "dev-box", time.Minute)
	kept := localTaskScope{SessionID: "chat_keep", RoleID: "companion", RequestID: "req_keep"}
	mustEnqueue(t, server.localQueue, kept.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_keep", Kind: "exec", Action: "render"}), "dev-box", time.Minute)

	server.localQueue.forgetSession("chat_gone")

	claimed := server.localQueue.claim("dev-box", []string{"exec"}, []string{"render"})
	if claimed == nil || claimed.OperationID != "op_keep" {
		t.Fatalf("claim = %+v, want only the surviving conversation's task", claimed)
	}
	if _, ok := server.localQueue.scopedOperation("op_gone", "chat_gone", "companion"); ok {
		t.Fatal("a deleted conversation's operation is still visible")
	}
}

// A task already handed to a device still belongs to the deleted conversation, so
// its caller has to be released instead of waiting out the whole timeout.
func TestDeletedConversationReleasesItsRunningTask(t *testing.T) {
	server := localAgentServer()
	scope := localTaskScope{SessionID: "chat_running", RoleID: "companion", RequestID: "req_running"}
	task := scope.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_running", Kind: "exec", Action: "render"})
	item := mustEnqueue(t, server.localQueue, task, "dev-box", time.Minute)
	if claimed := server.localQueue.claim("dev-box", []string{"exec"}, []string{"render"}); claimed == nil {
		t.Fatal("task was not claimed")
	}

	server.localQueue.forgetSession("chat_running")

	select {
	case receipt := <-item.waiting:
		if receipt.Status != "canceled" {
			t.Fatalf("receipt = %+v, want a cancellation", receipt)
		}
	default:
		t.Fatal("the waiting caller was not released")
	}
	if server.localQueue.cancelRequested(task.OperationID) {
		t.Fatal("a deleted conversation left a cancellation behind for the endpoint")
	}
}

// An endpoint list is operator-authored, so an ambiguous target is a configuration
// error. The old fallback took the first key of a map, whose order is random, and
// the same request ran on different machines from one call to the next.
func TestLocalAgentDeviceNeverPicksBetweenEndpoints(t *testing.T) {
	server := &Server{config: Config{LocalAgent: LocalAgentConfig{Devices: map[string]string{"b-box": "t1", "a-box": "t2"}}}}
	if device, err := server.localAgentDevice(); err == nil {
		t.Fatalf("two endpoints resolved to %q without a default", device)
	}
	server.config.LocalAgent.Devices = map[string]string{"only-box": "t"}
	if device, err := server.localAgentDevice(); err != nil || device != "only-box" {
		t.Fatalf("single endpoint = %q %v, want only-box", device, err)
	}
	server.config.LocalAgent.Devices = nil
	if device, err := server.localAgentDevice(); err == nil {
		t.Fatalf("no endpoint resolved to %q", device)
	}
	server.config.LocalAgent.Devices = map[string]string{"a-box": "t1", "b-box": "t2"}
	server.config.LocalAgent.DefaultDevice = "b-box"
	if device, err := server.localAgentDevice(); err != nil || device != "b-box" {
		t.Fatalf("default = %q %v, want b-box", device, err)
	}
}

// A job that could not pick a target must fail instead of queueing on a guess.
func TestLocalJobStartRefusesAmbiguousEndpoint(t *testing.T) {
	server := localAgentServer()
	server.config.LocalAgent.DefaultDevice = ""
	server.config.LocalAgent.Devices["other-box"] = "other-token"
	scope := localTaskScope{SessionID: "chat_amb", RoleID: "companion", RequestID: "req_amb"}
	if _, err := server.runLocalJobStart(context.Background(), json.RawMessage(`{"action":"render"}`), scope); err == nil {
		t.Fatal("an ambiguous endpoint started a job")
	}
	server.localQueue.mu.Lock()
	queued := len(server.localQueue.pending[""]) + len(server.localQueue.pending["dev-box"]) + len(server.localQueue.pending["other-box"])
	server.localQueue.mu.Unlock()
	if queued != 0 {
		t.Fatalf("%d tasks were queued for a refused request", queued)
	}
}

// A live connection can work indefinitely. Losing the device changes what
// the host knows, not what happened on the other end.
func TestLostEndpointDoesNotBlockForeverOrReplay(t *testing.T) {
	q := newLocalQueue()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_lost", SessionID: "chat_lost", Kind: "exec", Action: "render"}
	item := mustEnqueue(t, q, task, "dev-box", time.Minute)
	q.openStream("dev-box")
	if got, _ := q.claimTask("dev-box", nil, nil, true); got == nil {
		t.Fatal("not claimed")
	}
	q.mu.Lock()
	q.pruneExpiredLocked(time.Now().Add(2 * localReceiptGrace))
	q.mu.Unlock()
	if q.inflight[task.OperationID] == nil {
		t.Fatal("interrupted a live stream")
	}
	q.closeStream("dev-box")
	q.mu.Lock()
	q.pruneExpiredLocked(time.Now().Add(localReceiptGrace + time.Second))
	q.mu.Unlock()
	if q.operations[task.OperationID].Status != "interrupted" || len(item.waiting) != 1 {
		t.Fatal("lost endpoint kept a live operation")
	}
	if got, _ := q.claimTask("dev-box", nil, nil, true); got != nil {
		t.Fatal("task replayed")
	}
	receipt := localagent.Receipt{Protocol: localagent.Protocol, OperationID: task.OperationID, RequestSHA256: localTaskDigest(task), Status: "completed"}
	if _, _, _, err := q.complete("dev-box", receipt); err != nil || q.operations[task.OperationID].Status != "completed" {
		t.Fatalf("late receipt: %v", err)
	}
}

func TestExpiredTaskFailsWithoutAnyClaim(t *testing.T) {
	server := localAgentServer()
	scope := localTaskScope{SessionID: "chat_orphan", RoleID: "companion", RequestID: "req_orphan"}
	task := scope.bind(localagent.Task{Protocol: localagent.Protocol, OperationID: "op_orphan", Kind: "exec", Action: "render"})
	item := mustEnqueue(t, server.localQueue, task, "dev-box", -time.Second)
	if view, ok := server.localQueue.scopedOperation(task.OperationID, scope.SessionID, scope.RoleID); !ok || view.Status != "failed" {
		t.Fatalf("the agent's scoped query did not expire an offline task: %+v", view)
	}

	if _, operations := server.localQueue.snapshot(map[string]string{"dev-box": "token"}); len(operations) != 1 || operations[0].Status != "failed" {
		t.Fatalf("operations = %+v, want one failed entry", operations)
	}
	select {
	case receipt := <-item.waiting:
		if receipt.Status != "failed" {
			t.Fatalf("receipt = %+v, want a failure", receipt)
		}
	default:
		t.Fatal("expiry never notified the waiting caller")
	}
}

// A task the ledger could not record must not be reported as queued: after a
// restart nothing would explain where it came from.
func TestTaskThatCannotBeRecordedIsRefused(t *testing.T) {
	queue := newLocalQueue()
	// A directory cannot be replaced by a file, so every save fails on purpose.
	queue.statePath = t.TempDir()
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: "op_unsaved", SessionID: "chat_unsaved", Kind: "read", Path: "x.txt"}
	if _, err := queue.enqueue(task, "dev-box", time.Minute); err == nil {
		t.Fatal("enqueue reported success without recording the task")
	}
	queue.mu.Lock()
	pending := len(queue.pending["dev-box"])
	_, known := queue.operations[task.OperationID]
	_, tracked := queue.tasks[task.OperationID]
	queue.mu.Unlock()
	if pending != 0 || known || tracked {
		t.Fatalf("a refused task stayed in memory: pending=%d operation=%v task=%v", pending, known, tracked)
	}
}
