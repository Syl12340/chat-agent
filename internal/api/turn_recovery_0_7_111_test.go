package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

// newRecoveryFixture builds a session with real messages, one interrupted root turn
// and the checkpoint file a recovery reads. Demo mode keeps it off any provider.
func newRecoveryFixture(t *testing.T) (s *Server, id, root string, history int) {
	t.Helper()
	config := probe.DefaultConfig()
	config.Demo = true
	s, err := New(Config{Agent: config, DataDir: t.TempDir(), AccessToken: "fixture-recovery-0-7-111-access-token-32+"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	w := httptest.NewRecorder()
	s.create(w, httptest.NewRequest(http.MethodPost, "/api/sessions", nil))
	var info sessionInfo
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &info) != nil {
		t.Fatalf("session setup: %d %s", w.Code, w.Body)
	}
	sess, err := s.session(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	agent, err := probe.New(config, sess)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	if err := probe.Run(ctx, agent, config.Timeout, "先来一句话", nil); err != nil {
		t.Fatal(err)
	}
	history = len(sess.Messages())
	root = "root-recover-111"
	if _, _, err := s.turns.Enqueue(info.ID, root, "一个会中断的长任务", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.turns.Begin(info.ID, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.turns.InterruptRunning(info.ID, "模拟中断", history); err != nil {
		t.Fatal(err)
	}
	point := turnCheckpoint{RequestID: root, Step: 1, HistoryEnd: history}
	raw, _ := json.Marshal(point)
	if err := os.WriteFile(filepath.Join(s.runtime.Root(), info.ID, "turn-checkpoint.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	return s, info.ID, root, history
}

func postRecover(t *testing.T, s *Server, id, root string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/sessions/"+id+"/turns/"+root+"/recover", nil)
	req.SetPathValue("id", id)
	req.SetPathValue("request", root)
	w := httptest.NewRecorder()
	s.recoverTurn(w, req)
	return w
}

// A group of pending operations makes turn-state.json far larger than the old 8 KiB
// check, and that check silently skipped recovery. The same reader that writes 64 KiB
// must accept it.
func TestTurnRecoveryAcceptsLargeMultiOpState(t *testing.T) {
	s, id, root, history := newRecoveryFixture(t)
	point := probe.Checkpoint{State: probe.CheckpointWaiting, HistoryIndex: history}
	for i := 0; i < 60; i++ {
		point.PendingOperations = append(point.PendingOperations, probe.ReceiptCursor{
			Tool: "workspace_shell", Status: "running",
			OperationID:  fmt.Sprintf("job_%02d_%s", i, strings.Repeat("x", 100)),
			StdoutOffset: 3 << 20, StderrOffset: 3<<20 + 7,
		})
	}
	raw, err := json.Marshal(turnRunState{RequestID: root, Checkpoint: point})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= 8192 {
		t.Fatalf("fixture is %d bytes; the old limit must be exceeded to prove anything", len(raw))
	}
	if err := os.WriteFile(filepath.Join(s.runtime.Root(), id, "turn-state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	w := postRecover(t, s, id, root)
	if w.Code != http.StatusAccepted {
		t.Fatalf("recover: %d %s", w.Code, w.Body)
	}
	var turn turns.Turn
	if err := json.Unmarshal(w.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(turn.Content, "3145728") {
		t.Fatalf("the large log offset was dropped from the recovery hint: %q", turn.Content)
	}
	if !strings.Contains(turn.Content, "另有") {
		t.Fatalf("the hint did not say how many jobs were left out: %q", turn.Content)
	}
}

// A recovery turn can be interrupted before it writes its own checkpoint. The saved
// request ID is then the old root while the newest batch root is the first recovery
// turn, and recovery used to answer 409 forever.
func TestTurnRecoveryAllowsSecondRecoveryAfterInterruptedFirstRecovery(t *testing.T) {
	s, id, root, history := newRecoveryFixture(t)
	first := recoveryID(root)
	if err := s.turns.Pause(id, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.turns.Enqueue(id, first, "第一次恢复", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.turns.Begin(id, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.turns.InterruptRunning(id, "再次中断", history); err != nil {
		t.Fatal(err)
	}

	w := postRecover(t, s, id, root)
	if w.Code != http.StatusAccepted {
		t.Fatalf("second recovery: %d %s", w.Code, w.Body)
	}
	var turn turns.Turn
	if err := json.Unmarshal(w.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	want := recoveryAttemptID(root, 1)
	if turn.ID != want {
		t.Fatalf("second recovery id = %q, want a distinct attempt %q", turn.ID, want)
	}
}

// A finished or running recovery stays idempotent: the same URL must return it, not
// start another attempt.
func TestTurnRecoveryIsIdempotentForAnActiveAttempt(t *testing.T) {
	s, id, root, _ := newRecoveryFixture(t)
	first := recoveryID(root)
	if err := s.turns.Pause(id, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.turns.Enqueue(id, first, "恢复中", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.turns.Begin(id, 0, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.turns.Finish(id, first, "completed", "已完成", "", 0, nil); err != nil {
		t.Fatal(err)
	}

	w := postRecover(t, s, id, root)
	if w.Code != http.StatusOK {
		t.Fatalf("idempotent recovery: %d %s", w.Code, w.Body)
	}
	var turn turns.Turn
	if err := json.Unmarshal(w.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.ID != first {
		t.Fatalf("returned %q, want the existing attempt %q", turn.ID, first)
	}
}

// A long log position is still a position. The hint used to drop any job past 2 MiB
// and return nothing at all for a group larger than MaxReceiptGroup.
func TestReceiptRecoveryHintPreservesLargeOffsetsAndTruncatesGracefully(t *testing.T) {
	point := probe.Checkpoint{}
	for i := 0; i < probe.MaxReceiptGroup+2; i++ {
		point.PendingOperations = append(point.PendingOperations, probe.ReceiptCursor{
			Tool: "workspace_shell", OperationID: fmt.Sprintf("job_%02d", i),
			StdoutOffset: 3 << 20, StderrOffset: 3<<20 + 7,
		})
	}
	hint := receiptRecoveryHint(point)
	if got := strings.Count(hint, "中断时在等待"); got != probe.MaxReceiptGroup {
		t.Fatalf("hint listed %d jobs, want the first %d", got, probe.MaxReceiptGroup)
	}
	if !strings.Contains(hint, "3145728") || !strings.Contains(hint, "3145735") {
		t.Fatalf("a 3 MiB log offset was dropped: %q", hint)
	}
	if strings.Contains(hint, "job_17") {
		t.Fatalf("hint listed a job past the cap: %q", hint)
	}
	if !strings.Contains(hint, "另有 2 个") {
		t.Fatalf("hint did not mention the two jobs left out: %q", hint)
	}
}
