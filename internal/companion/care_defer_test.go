package companion

import (
	"errors"
	"testing"
	"time"
)

func TestDeferCareMovesDueAtAndBumpsRevision(t *testing.T) {
	store, err := OpenLife(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.state.Care = append(store.state.Care, CareItem{
		ID: "c1", RoleID: "companion", Title: "看看进展", Status: "due", Revision: 1,
		DueAt: now.Add(-time.Hour), CreatedAt: now.Add(-2 * time.Hour),
	})
	store.mu.Unlock()

	until := now.Add(3 * time.Hour)
	got, err := store.DeferCare("companion", "c1", 1, until)
	if err != nil {
		t.Fatal(err)
	}
	if !got.DueAt.Equal(until.UTC()) || got.Revision != 2 || got.Status != "due" {
		t.Fatalf("defer did not move the due time: %+v", got)
	}
	if _, err = store.DeferCare("companion", "c1", 1, until); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if _, err = store.DeferCare("companion", "missing", 1, until); !errors.Is(err, ErrLifeNotFound) {
		t.Fatalf("unknown care id: %v", err)
	}
}

func TestDeferCareRejectsNonDueItems(t *testing.T) {
	store, err := OpenLife(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	store.mu.Lock()
	store.state.Care = append(store.state.Care, CareItem{
		ID: "c2", RoleID: "companion", Title: "已经发过", Status: "ready", Revision: 1,
		DueAt: now.Add(-time.Hour), CreatedAt: now.Add(-2 * time.Hour),
	})
	store.mu.Unlock()
	if _, err = store.DeferCare("companion", "c2", 1, now.Add(time.Hour)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deferred a delivered item: %v", err)
	}
}
