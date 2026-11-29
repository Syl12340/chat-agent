package probe

import (
	"os"
	"path/filepath"
	"testing"
)

// DropTail replaces the journal file underneath the writer. If the swap fails, the
// session is left with no writer and a closed handle - and an append after that would
// encode a record, find nothing to hand it to, and report success without writing.
// The session must instead refuse, so the failure is visible where it is decided.
func TestDropTailFailureLeavesASessionThatRefusesWrites(t *testing.T) {
	dir := t.TempDir()
	agent, key := "companion", "dropfail"
	sub := filepath.Join(dir, agent)
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	session, err := OpenSession(dir, agent, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.append(Message{Role: "user", Content: "first"}); err != nil {
		t.Fatal(err)
	}
	// The state a failed swap leaves behind: the journal is open, the writer is gone.
	// Reproduce it directly, because the swap's own failure points sit behind an
	// unwritable directory and an unopenable replacement, neither of which a test can
	// reach once the file is already open.
	if closeErr := session.log.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	session.log = nil
	if err := session.append(Message{Role: "user", Content: "after"}); err == nil {
		t.Fatal("an append with no writer reported success")
	}
	// And it stays refused, so a caller retrying does not get a different answer.
	if err := session.append(Message{Role: "user", Content: "again"}); err == nil {
		t.Fatal("a second append with no writer reported success")
	}
}

// A rewrite that succeeds keeps the session writable: the writer is rebuilt on the
// replacement file rather than left nil.
func TestDropTailSuccessKeepsWriting(t *testing.T) {
	dir := t.TempDir()
	agent, key := "companion", "dropok"
	if err := os.MkdirAll(filepath.Join(dir, agent), 0700); err != nil {
		t.Fatal(err)
	}
	session, err := OpenSession(dir, agent, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"one", "two", "three"} {
		if err := session.append(Message{Role: "user", Content: content}); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := session.DropTail(1)
	if err != nil || removed != 1 {
		t.Fatalf("DropTail = %d, %v", removed, err)
	}
	if err := session.append(Message{Role: "user", Content: "four"}); err != nil {
		t.Fatalf("append after rewrite: %v", err)
	}
	if got := len(session.Messages()); got != 3 {
		t.Fatalf("messages = %d, want 3 (three added, one dropped, one more)", got)
	}
	// Reopen and confirm the rewrite landed on disk, not just in memory.
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenSession(dir, agent, key)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	messages := reopened.Messages()
	if len(messages) != 3 {
		t.Fatalf("reopened with %d messages, want 3", len(messages))
	}
	if messages[len(messages)-1].Content != "four" {
		t.Fatalf("last message = %q", messages[len(messages)-1].Content)
	}
}
