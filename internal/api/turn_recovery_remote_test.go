package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"chat-agent/internal/localagent"
	"chat-agent/internal/probe"
)

func TestRemoteReceiptWakesInterruptedTurnOnce(t *testing.T) {
	config := probe.DefaultConfig()
	config.Demo = true
	s, err := New(Config{Agent: config, DataDir: t.TempDir(), AccessToken: "fixture-remote-recovery-test-token"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	w := httptest.NewRecorder()
	s.create(w, httptest.NewRequest(http.MethodPost, "/api/sessions", nil))
	var info sessionInfo
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &info) != nil {
		t.Fatalf("session setup: %d %s", w.Code, w.Body)
	}
	session, err := s.session(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := probe.New(config, session)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := probe.Run(ctx, agent, config.Timeout, "original remote task", nil); err != nil {
		t.Fatal(err)
	}
	const requestID, from, op = "original", "device-fixture", "op_restored"
	if _, _, err := s.turns.Enqueue(info.ID, requestID, "original remote task", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.turns.Begin(info.ID, 0, nil); err != nil {
		t.Fatal(err)
	}
	history := len(session.Messages())
	if err := s.turns.Finish(info.ID, requestID, "interrupted", "", "", history, nil); err != nil {
		t.Fatal(err)
	}
	task := localagent.Task{Protocol: localagent.Protocol, OperationID: op, SessionID: info.ID,
		RoleID: session.RoleID(), RequestID: requestID, Kind: "exec", Action: "fixture"}
	mustEnqueue(t, s.localQueue, task, from, time.Minute)
	if s.localQueue.claim(from, nil, nil) == nil {
		t.Fatal("fixture did not dispatch")
	}
	queue := newLocalQueue(s.localQueue.statePath)
	s.localQueue = queue
	checkpoint := turnRunState{RequestID: requestID, Checkpoint: probe.Checkpoint{
		State: probe.CheckpointRemote, HistoryIndex: history, PendingOperationID: op}}
	raw, _ := json.Marshal(checkpoint)
	if err := os.WriteFile(filepath.Join(s.runtime.Root(), info.ID, "turn-state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	receipt := localagent.Receipt{Protocol: localagent.Protocol, OperationID: op,
		RequestSHA256: localagent.TaskDigest(task), Status: "completed", Output: "fixture result"}
	if _, _, _, err := queue.complete(from, receipt); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for _, id := range []string{"busy-1", "busy-2", "busy-3", "busy-4"} {
		s.runs[id] = &runState{done: make(chan struct{})}
	}
	s.mu.Unlock()
	s.resumeReconciledRemote(op)
	s.mu.Lock()
	_, deferred := s.remoteRecoveries[op]
	busy := s.runs["busy-1"]
	s.mu.Unlock()
	if !deferred {
		t.Fatal("completed receipt was dropped at worker capacity")
	}
	s.releaseRun("busy-1", busy)
	s.mu.Lock()
	for _, id := range []string{"busy-2", "busy-3", "busy-4"} {
		delete(s.runs, id)
	}
	s.mu.Unlock()
	s.resumeReconciledRemote(op)
	items, _, err := s.turns.List(info.ID)
	if err != nil || len(items) != 2 || items[1].ID != recoveryID(requestID) {
		t.Fatalf("expected one recovery turn: %+v %v", items, err)
	}
	if queue.claim(from, nil, nil) != nil {
		t.Fatal("remote command was queued again")
	}
}
