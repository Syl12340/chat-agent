package api

import (
	"chat-agent/internal/probe"
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParkedRunYieldsAndReclaimsSlot(t *testing.T) {
	state := &runState{}
	s := Server{runs: map[string]*runState{"a": state, "b": {}, "c": {}, "d": {}}}
	if s.canStartLocked() {
		t.Fatal("exceeded capacity")
	}
	err := s.parkReceipt("a", state)(t.Context(), probe.Checkpoint{State: probe.CheckpointWaiting}, func(context.Context) error {
		if !s.canStartLocked() || s.runs["a"] != state || state.waiting == nil {
			t.Fatal("lost session or no free slot")
		}
		return nil
	})
	if err != nil || s.canStartLocked() || state.waiting != nil {
		t.Fatal("did not resume", err)
	}
}

func TestReceiptRecoveryKeepsAllOriginalCursors(t *testing.T) {
	point := probe.Checkpoint{WaitingTool: "workspace_shell", PendingOperationID: "job_a", StdoutOffset: 12}
	if !strings.Contains(receiptRecoveryHint(point), "job_a") {
		t.Fatal("legacy cursor lost")
	}
	point.PendingOperations = []probe.ReceiptCursor{
		{Tool: "workspace_shell", OperationID: "job_a", StdoutOffset: 12, StderrOffset: 3},
		{Tool: "local_job_status", OperationID: "op_b"},
		{Tool: "local_job_start", OperationID: "bad"},
	}
	hint := receiptRecoveryHint(point)
	if !strings.Contains(hint, "12、3") || strings.Count(hint, "job_a") != 1 || !strings.Contains(hint, "op_b") || strings.Contains(hint, "bad") {
		t.Fatal(hint)
	}
}

func TestChannelLedgerRecoveryIsSessionScoped(t *testing.T) {
	cfg := Config{DataDir: t.TempDir(), Agent: probe.DefaultConfig(), AccessToken: strings.Repeat("a", 40), AstrBot: AstrBotConfig{Enabled: true, Secret: strings.Repeat("b", 40), RoleID: "companion"}}
	cfg.Agent.Demo = true
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var ids, paths []string
	for i := range 2 {
		rid := fmt.Sprintf("item-%d", i)
		input := qqEnvelope(rid, "hello", rid)
		input.Conversation.ID = rid
		m, _, err := s.ensureAstrBotSession(input)
		if err != nil {
			t.Fatal(err)
		}
		id := m.SessionID
		if _, _, err = s.astrbot.store.Accept(input, rid); err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.turns.Enqueue(id, rid, "hello", "auto"); err != nil {
			t.Fatal(err)
		}
		if err = s.astrbot.store.SetInboxState(rid, "queued", id); err != nil {
			t.Fatal(err)
		}
		path, err := s.runtime.TurnsPath(id)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		ids = append(ids, id)
	}
	if err = s.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if err = os.Rename(path, path+".missing"); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(paths[1]+".bak", []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close(context.Background())
	if _, paused, err := restarted.turns.List(ids[0]); err != nil || !paused {
		t.Fatalf("restored queue: %v %v", paused, err)
	}
	if _, err = restarted.session(ids[1]); err == nil {
		t.Fatal("unrecoverable ledger was not isolated")
	}
	if err = restarted.runtime.Create("other", "companion"); err != nil {
		t.Fatal(err)
	}
	if _, err = restarted.session("other"); err != nil {
		t.Fatal(err)
	}
}

func TestIMWaitsForCapacityAndRechecksBinding(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprint(revoke), func(t *testing.T) {
			s := qqTestServer(t)
			q, store := qqTestIntegration(t, s)
			s.turnObserver = q
			in := qqEnvelope("waiting", "hello", "payload")
			for i := range 4 {
				id := fmt.Sprint(i)
				s.runs[id] = &runState{done: make(chan struct{}), cancel: func() {}}
			}
			defer func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				for i := range 4 {
					delete(s.runs, fmt.Sprint(i))
				}
			}()
			for range 2 {
				if err := q.receive(t.Context(), in); err != nil {
					t.Fatal(err)
				}
			}
			items := store.QueuedInbox()
			if len(items) != 1 {
				t.Fatalf("inbox count %d", len(items))
			}
			id := items[0].SessionID
			if pending, err := s.turns.WaitingTurns(id); err != nil || len(pending) != 1 {
				t.Fatalf("pending=%d err=%v", len(pending), err)
			}
			if revoke {
				owner, _ := s.identities.Resolve(in.Platform, in.AccountID, in.Sender.ID)
				if _, err := s.identities.Revoke(owner.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := s.identities.Bind(ownerPrincipalID, in.Platform, in.AccountID, in.Sender.ID); err != nil {
					t.Fatal(err)
				}
			}
			// Reconstruct wakeups from the stores before a slot becomes free.
			s.capacityQueue = nil
			s.restoreCapacityQueue()
			s.releaseRun("0", s.runs["0"])
			s.mu.Lock()
			state := s.runs[id]
			s.mu.Unlock()
			if state == nil {
				t.Fatal("slot release did not wake the channel")
			}
			select {
			case <-state.done:
			case <-time.After(7 * time.Second):
				t.Fatal("channel worker did not settle")
			}
			turn, err := s.turns.Get(id, in.EventID)
			if err != nil {
				t.Fatal(err)
			}
			sess, err := s.session(id)
			if err != nil {
				t.Fatal(err)
			}
			_, sent, err := store.ClaimPending()
			if err != nil {
				t.Fatal(err)
			}
			if revoke && (turn.Status != "canceled" || sent || len(sess.Messages()) != 0) {
				t.Fatal("revoked input reached model or outbox")
			}
			if !revoke && (turn.Status != "completed" || !sent || len(sess.Messages()) != 2) {
				t.Fatalf("waiting input lost: %s", turn.Status)
			}
		})
	}
}

type settlingObserver struct{ entered, resume chan struct{} }

func (o settlingObserver) TurnCompleted(ctx context.Context, item TurnCompletion) error {
	if item.RequestID == "first" {
		close(o.entered)
		select {
		case <-o.resume:
		case <-ctx.Done():
		}
	}
	return nil
}
func TestLateSupplementIsNextTurn(t *testing.T) {
	s := qqTestServer(t)
	obs := settlingObserver{make(chan struct{}), make(chan struct{})}
	s.turnObserver = obs
	const sid = "settling"
	if err := s.runtime.Create(sid, "companion"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.SubmitTurn(t.Context(), TurnSubmission{SessionID: sid, RequestID: "first", Content: "first"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-obs.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("never entered observer")
	}
	turn, _, err := s.SubmitTurn(t.Context(), TurnSubmission{SessionID: sid, RequestID: "late", Content: "late", Supplement: true})
	close(obs.resume)
	if err != nil || turn.QueueDisposition != "next_turn" || turn.Status != "queued" {
		t.Fatalf("late supplement=%+v err=%v", turn, err)
	}
	s.mu.Lock()
	worker := s.runs[sid]
	s.mu.Unlock()
	if worker != nil {
		select {
		case <-worker.done:
		case <-time.After(5 * time.Second):
			t.Fatal("not drained")
		}
	}
	if got, err := s.turns.Get(sid, "late"); err != nil || got.Status != "completed" {
		t.Fatalf("late input not processed: %v %v", got.Status, err)
	}
}
