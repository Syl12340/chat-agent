package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

// The first recovery is interrupted before it writes a new checkpoint. The saved
// position then equals the new batch's StartIndex (the real worker begins at the
// history length), which the recovery check used to reject with 409.
func TestTurnRecoveryAfterInterruptedFirstRecoveryAtRealStartIndex(t *testing.T) {
	s, id, root, history := newRecoveryFixture(t)
	first := recoveryID(root)
	if _, _, err := s.turns.ResumeCheckpoint(id, first, root, "继续原任务", "", ""); err != nil {
		t.Fatal(err)
	}
	got, err := s.turns.Begin(id, history, nil)
	if err != nil || len(got) != 1 {
		t.Fatalf("begin recovery: %+v %v", got, err)
	}
	if got[0].StartIndex != history {
		t.Fatalf("recovery start = %d, want the real history length %d", got[0].StartIndex, history)
	}
	if err := s.turns.InterruptRunning(id, "再次中断", history); err != nil {
		t.Fatal(err)
	}
	point, err := s.readTurnCheckpoint(id)
	if err != nil || point.HistoryEnd != history {
		t.Fatalf("checkpoint = %+v err=%v", point, err)
	}
	w := postRecover(t, s, id, root)
	if w.Code != http.StatusAccepted {
		t.Fatalf("second recovery: %d %s", w.Code, w.Body)
	}
	var turn turns.Turn
	if err := json.Unmarshal(w.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	if want := recoveryAttemptID(root, 1); turn.ID != want {
		t.Fatalf("second recovery id = %q, want %q", turn.ID, want)
	}
}

func TestTurnRecoveryAfterRepeatedHistoryGrowth(t *testing.T) {
	s, id, root, _ := newRecoveryFixture(t)
	session, err := s.session(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg := probe.DefaultConfig()
	cfg.Demo = true
	prev := root
	for i := range 2 {
		next := recoveryAttemptID(root, i)
		if _, _, err := s.turns.ResumeCheckpoint(id, next, prev, "继续", "", ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.turns.Begin(id, len(session.Messages()), nil); err != nil {
			t.Fatal(err)
		}
		agent, err := probe.New(cfg, session)
		if err != nil {
			t.Fatal(err)
		}
		if err := probe.Run(t.Context(), agent, cfg.Timeout, "继续", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.turns.InterruptRunning(id, "中断", len(session.Messages())); err != nil {
			t.Fatal(err)
		}
		prev = next
	}
	if w := postRecover(t, s, id, root); w.Code != http.StatusAccepted {
		t.Fatalf("third recovery: %d %s", w.Code, w.Body)
	}
}
