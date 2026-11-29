package probe

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// A turn that reports itself saved has to mean the transcript is on disk. Barrier is
// that promise, so the test reads the file straight after it returns - not after a
// sleep, which would test the writer's luck rather than its guarantee.
func TestBarrierMeansTheRecordsAreOnDisk(t *testing.T) {
	log, path := tempLog(t)
	for _, content := range []string{"first", "second", "third"} {
		if _, err := log.Notify(encodedRecord(t, content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Barrier(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first", "second", "third"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("%q was not durable at the barrier: %q", want, data)
		}
	}
}

// Waiting for a position that was already reached returns immediately instead of
// sleeping for the poll interval.
func TestWaitDurableReturnsForAnAlreadyWrittenPosition(t *testing.T) {
	log, _ := tempLog(t)
	seq, err := log.Notify(encodedRecord(t, "quick"))
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Barrier(context.Background()); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := log.WaitDurable(context.Background(), seq); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("a satisfied wait took %v", elapsed)
	}
	// Position zero means nothing to wait for.
	if err := log.WaitDurable(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

// A caller in a hurry gives up, but the record may still reach the disk. The
// contract is that a timeout reports an unknown outcome rather than a retryable
// failure, so the log must not be left in a failing state by one.
func TestBarrierTimeoutDoesNotFailTheLog(t *testing.T) {
	log, _ := tempLog(t)
	if _, err := log.Notify(encodedRecord(t, "slow")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := log.Barrier(ctx); err == nil {
		t.Fatal("a cancelled barrier reported durability")
	}
	if err := log.Failure(); err != nil {
		t.Fatalf("a cancelled wait marked the log failing: %v", err)
	}
	// The log still works afterwards.
	if _, err := log.Notify(encodedRecord(t, "after")); err != nil {
		t.Fatal(err)
	}
	if err := log.Barrier(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
}

// A failed write has to wake a waiter with the error instead of leaving it to time
// out and guess.
func TestBarrierReportsAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/session.jsonl"
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		t.Fatal(err)
	}
	log := NewLog(file)
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	_, _ = log.Notify(encodedRecord(t, "doomed"))
	if err := log.Barrier(context.Background()); err == nil {
		t.Fatal("barrier succeeded over a failed write")
	}
	_ = log.Close()
}

// Waiting on a closed log must not hang: shutdown can race a settlement. The answer
// may be either outcome and both are honest - Close drains the queue, so everything
// accepted really is durable, and a wait that named an unreachable position still has
// to return instead of blocking the caller forever.
func TestBarrierOnAClosedLogReturns(t *testing.T) {
	log, _ := tempLog(t)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- log.Barrier(context.Background()) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("waiting on a closed log hung")
	}
}

// A session exposes the same barrier, and a session without a file (NewSession) has
// nothing to wait for.
func TestSessionBarrier(t *testing.T) {
	memory := NewSession()
	if err := memory.Barrier(context.Background()); err != nil {
		t.Fatalf("in-memory session barrier: %v", err)
	}
	dir := t.TempDir()
	session, err := OpenSession(dir, "companion", "barrier")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.append(Message{Role: "user", Content: "persist me"}); err != nil {
		t.Fatal(err)
	}
	if err := session.Barrier(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Read the journal directly: Barrier promises the file, not the memory copy.
	data, err := os.ReadFile(session.file.Name())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "persist me") {
		t.Fatalf("record was not durable: %q", data)
	}
}
