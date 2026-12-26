package courseware

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestReviewStoreGradePersistsAndReopens(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenReviews(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	card, err := store.Grade("companion", "card-1", "doc-1", "第一题", "session-1", RatingGood, now)
	if err != nil {
		t.Fatal(err)
	}
	if card.RoleID != "companion" || card.ID != "card-1" || card.DocumentID != "doc-1" || card.Title != "第一题" {
		t.Fatalf("unexpected card metadata: %+v", card)
	}
	if card.State.Stability <= 0 || card.State.Reps != 1 || card.State.DueAt.Before(now) {
		t.Fatalf("first grade did not schedule: %+v", card.State)
	}
	reopened, err := OpenReviews(dir)
	if err != nil {
		t.Fatal(err)
	}
	cards := reopened.Cards("companion")
	if len(cards) != 1 || cards[0].ID != "card-1" || cards[0].State.Reps != 1 {
		t.Fatalf("card did not survive reopen: %+v", cards)
	}
	if _, err = store.Grade("companion", "card-1", "", "", "", ReviewRating(7), now); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("invalid rating accepted: %v", err)
	}
	if _, err = store.Grade("", "card-1", "", "", "", RatingGood, now); !errors.Is(err, ErrReviewInvalid) {
		t.Fatalf("empty role accepted: %v", err)
	}
}

func TestReviewStoreAgainCountsLapseAndKeepsMetadata(t *testing.T) {
	store, err := OpenReviews(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	first, err := store.Grade("companion", "card-2", "doc-9", "第二题", "session-2", RatingGood, now)
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Grade("companion", "card-2", "", "", "", RatingAgain, now.Add(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if second.State.Lapses != 1 || second.State.Reps != 2 {
		t.Fatalf("lapse counters wrong: %+v", second.State)
	}
	if second.State.Stability >= first.State.Stability {
		t.Fatalf("lapse did not shrink stability: %v -> %v", first.State.Stability, second.State.Stability)
	}
	if second.DocumentID != "doc-9" || second.Title != "第二题" || second.SessionID != "session-2" {
		t.Fatalf("metadata lost on re-grade: %+v", second)
	}
	if len(store.Cards("companion")) != 1 {
		t.Fatal("re-grading created a second card")
	}
	if len(store.Cards("other-role")) != 0 {
		t.Fatal("card leaked to another role")
	}
}

func TestReviewSummaryCountsDueTodayAndMastery(t *testing.T) {
	store, err := OpenReviews(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	if _, err = store.Grade("companion", "card-a", "", "A", "", RatingGood, now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Grade("companion", "card-b", "", "B", "", RatingGood, now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Grade("companion", "card-c", "", "C", "", RatingGood, now); err != nil {
		t.Fatal(err)
	}
	// Make two cards due now, one of them masterfully stable.
	store.mu.Lock()
	a := store.items[reviewKey("companion", "card-a")]
	a.State.DueAt = now.Add(-2 * time.Hour)
	store.items[reviewKey("companion", "card-a")] = a
	c := store.items[reviewKey("companion", "card-c")]
	c.State.DueAt = now.Add(-time.Minute)
	c.State.Stability = 60
	store.items[reviewKey("companion", "card-c")] = c
	store.mu.Unlock()

	summary := store.Summary("companion", now, time.UTC)
	if summary.Total != 3 || summary.Due != 2 || summary.TodayDue != 2 {
		t.Fatalf("unexpected counts: %+v", summary)
	}
	if summary.Mastered != 1 {
		t.Fatalf("mastered = %d, want 1", summary.Mastered)
	}
	wantMastery := (Mastery(MemoryState{Stability: 60}) + 2*Mastery(MemoryState{Stability: DefaultFSRSWeights[2]})) / 3
	if math.Abs(summary.Mastery-wantMastery) > 1e-9 {
		t.Fatalf("mastery = %v, want %v", summary.Mastery, wantMastery)
	}
	if len(summary.Items) != 3 || summary.Items[0].ID != "card-a" {
		t.Fatalf("items not most-urgent first: %+v", summary.Items)
	}
	empty := store.Summary("nobody", now, nil)
	if empty.Total != 0 || empty.Mastery != 0 || empty.Items == nil {
		t.Fatalf("empty summary: %+v", empty)
	}
}
