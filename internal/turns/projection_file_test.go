package turns

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectionRecoveryPausesAndDoesNotReplay(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id := "fixture"
	if _, _, err := s.Enqueue(id, "request", "hello", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Begin(id, 0, func(Turn) bool { return true }); err != nil {
		t.Fatal(err)
	}
	s.Forget(id)
	primary := filepath.Join(dir, id+".json")
	if err := os.WriteFile(primary, []byte(`{"version":`), 0600); err != nil {
		t.Fatal(err)
	}
	items, paused, err := s.List(id)
	if err != nil || !paused || len(items) != 1 || items[0].Status != "interrupted" {
		t.Fatalf("unexpected restored state: %+v, paused=%t, %v", items, paused, err)
	}
	if queued, _, err := s.HasQueued(id); queued || err != nil {
		t.Fatalf("backup made an uncertain request runnable: %t, %v", queued, err)
	}
	matches, err := filepath.Glob(primary + ".corrupt.*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("invalid primary was not quarantined: %v, %v", matches, err)
	}
	if err := s.Remove(id, "request"); err != nil {
		t.Fatal(err)
	}
	for _, path := range append(matches, primary+".bak") {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("deleted record still has an on-disk copy: %v", err)
		}
	}
}

func TestFailedWriteDoesNotPublishCandidate(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, _, err := s.Enqueue("fixture", "original", "hello", "auto"); err != nil {
		t.Fatal(err)
	}
	blocked := filepath.Join(dir, "fixture.json.bak")
	if err := os.Mkdir(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Enqueue("fixture", "rejected", "never committed", "auto"); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	items, _, err := s.List("fixture")
	if err != nil || len(items) != 1 || items[0].ID != "original" {
		t.Fatalf("uncommitted record remained in the cache: %+v, %v", items, err)
	}
}
