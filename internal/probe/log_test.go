package probe

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tempLog(t *testing.T) (*Log, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		t.Fatal(err)
	}
	log := NewLog(file)
	// Windows refuses to remove a directory while a handle inside it is open, and a
	// leaked writer would also keep writing after the test ended.
	t.Cleanup(func() { _ = log.Close() })
	return log, path
}

func encodedRecord(t *testing.T, content string) []byte {
	t.Helper()
	data, err := json.Marshal(sessionRecord{Version: 3, Messages: []Message{{Role: "user", Content: content}}})
	if err != nil {
		t.Fatal(err)
	}
	return append(data, '\n')
}

// Records have to reach the file in the order they were accepted. The writer owns
// that guarantee now; a reordering would put a tool result before its call and the
// whole journal would decode into a different conversation.
func TestLogKeepsAcceptOrder(t *testing.T) {
	log, path := tempLog(t)
	for _, content := range []string{"one", "two", "three"} {
		if _, err := log.Notify(encodedRecord(t, content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("wrote %d lines, want 3: %q", len(lines), data)
	}
	for index, want := range []string{"one", "two", "three"} {
		if !strings.Contains(lines[index], want) {
			t.Fatalf("line %d = %q, want %s", index, lines[index], want)
		}
	}
}

// Close is the only promise that everything accepted is on disk. A caller that
// closes after a burst must find the whole burst.
func TestLogCloseFlushesWhatIsQueued(t *testing.T) {
	log, path := tempLog(t)
	const count = 50
	for index := 0; index < count; index++ {
		if _, err := log.Notify(encodedRecord(t, "burst")); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), "burst"); got != count {
		t.Fatalf("flushed %d of %d records", got, count)
	}
}

// A closed log must refuse rather than accept into a dead writer.
func TestLogRefusesAfterClose(t *testing.T) {
	log, _ := tempLog(t)
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Notify(encodedRecord(t, "late")); err == nil {
		t.Fatal("a closed log accepted a record")
	}
	// Closing twice is not an error; shutdown paths are not always single-shot.
	if err := log.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}

// A write failure has to be visible to the caller that keeps accepting work it
// cannot keep.
func TestLogReportsAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	file, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0600)
	if err != nil {
		t.Fatal(err)
	}
	log := NewLog(file)
	// Close the descriptor behind the writer's back: the next write fails.
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Notify(encodedRecord(t, "doomed")); err != nil {
		// The queue accepted it; the failure surfaces on the writer.
		t.Logf("notify reported: %v", err)
	}
	deadline := make(chan struct{})
	go func() {
		for log.Failure() == nil {
			// spin briefly; the writer records the failure asynchronously
		}
		close(deadline)
	}()
	<-deadline
	if log.Failure() == nil {
		t.Fatal("a failed write was not reported")
	}
	// A caller that sees the failure must be refused immediately.
	if _, err := log.Notify(encodedRecord(t, "after")); err == nil {
		t.Fatal("a failing log accepted more work")
	}
	_ = log.Close()
}

// A session with no file (NewSession) has no log, and every path must survive that.
func TestNilLogIsInert(t *testing.T) {
	var log *Log
	if log.Failure() != nil {
		t.Fatal("nil log reported a failure")
	}
	if _, err := log.Notify([]byte("{}\n")); err != nil {
		t.Fatalf("nil log refused a record: %v", err)
	}
	if err := log.Close(); err != nil {
		t.Fatalf("nil log failed to close: %v", err)
	}
}
