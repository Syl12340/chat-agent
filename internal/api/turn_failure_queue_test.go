package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

// heldFailureFixture fails the first call only after it is released, so a second
// message can be accepted while the first turn is still running. That is the state
// the queue has to survive: a turn ends while something is already waiting for it.
type heldFailureFixture struct {
	calls atomic.Int32
	gate  chan struct{}
}

func (p *heldFailureFixture) Stream(ctx context.Context, _ probe.ModelRequest, _ func(probe.Event)) (probe.Message, error) {
	if p.calls.Add(1) == 1 {
		select {
		case <-p.gate:
		case <-ctx.Done():
		}
		return probe.Message{}, &probe.ModelError{Kind: "http", HTTPStatus: 429}
	}
	return probe.Message{Role: "assistant", Content: "fixture reply"}, nil
}

// A turn that fails while another message is already queued must leave that message
// waiting for a person, not waiting for a worker that has exited.
func TestFailedTurnLeavesTheQueuePausedAndRecoverable(t *testing.T) {
	const token = "queue-failure-fixture-token-over-32"
	p := &heldFailureFixture{gate: make(chan struct{})}
	c := probe.DefaultConfig()
	c.Model = "fixture"
	c.Provider = p
	app, err := New(Config{Agent: c, DataDir: t.TempDir(), AccessToken: token})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(context.Background())
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		return w
	}
	var session sessionInfo
	if w := call("POST", "/api/sessions", map[string]string{}); w.Code != 201 {
		t.Fatalf("create session: %d %s", w.Code, w.Body.String())
	} else if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	base := "/api/sessions/" + session.ID

	if w := call("POST", base+"/turns", map[string]string{"request_id": "first", "content": "first"}); w.Code != 202 {
		t.Fatalf("first turn: %d %s", w.Code, w.Body.String())
	}
	// Wait until the provider holds the first turn, then queue behind it.
	deadline := time.Now().Add(5 * time.Second)
	for p.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if p.calls.Load() == 0 {
		t.Fatal("the provider was never called")
	}
	if w := call("POST", base+"/turns", map[string]string{"request_id": "second", "content": "second"}); w.Code != 202 {
		t.Fatalf("second turn: %d %s", w.Code, w.Body.String())
	}

	close(p.gate) // let the first turn fail

	// The failed turn has to settle, and the queued one must still be waiting.
	settled := time.Now().Add(5 * time.Second)
	for time.Now().Before(settled) {
		turn, err := app.turns.Get(session.ID, "first")
		if err == nil && turn.Status == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	first, err := app.turns.Get(session.ID, "first")
	if err != nil || first.Status != "failed" {
		t.Fatalf("first turn = %#v err=%v", first, err)
	}
	second, err := app.turns.Get(session.ID, "second")
	if err != nil || (second.Status != "queued" && second.Status != "pending") {
		t.Fatalf("the queued turn should be untouched, got %#v err=%v", second, err)
	}
	// A pause that only reached the log is not a pause: it has to be readable here.
	more, paused, err := app.turns.HasQueued(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !more {
		t.Fatal("the second turn should still be in the queue")
	}
	if !paused {
		t.Fatal("a failed turn must leave the queue paused, or nothing will run it")
	}
	// Nothing runs the second turn on its own.
	if got := p.calls.Load(); got != 1 {
		t.Fatalf("provider calls after the failure = %d, want 1", got)
	}

	// Continuing is explicit, and it runs the waiting message exactly once.
	if w := call("POST", base+"/turns/resume", map[string]string{}); w.Code != 200 {
		t.Fatalf("resume: %d %s", w.Code, w.Body.String())
	}
	done := time.Now().Add(5 * time.Second)
	var finished turns.Turn
	for time.Now().Before(done) {
		turn, err := app.turns.Get(session.ID, "second")
		if err == nil && turn.Status == "completed" {
			finished = turn
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if finished.Status != "completed" {
		t.Fatalf("second turn did not complete: %#v", finished)
	}
	if got := p.calls.Load(); got != 2 {
		t.Fatalf("provider calls after resume = %d, want 2: the queued message runs once", got)
	}
}
