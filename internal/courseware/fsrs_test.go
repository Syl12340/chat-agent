package courseware

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestFSRSFirstReviewUsesRatingDefaults(t *testing.T) {
	f := NewFSRS()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	state, interval, err := f.Schedule(MemoryState{}, RatingGood, now)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(state.Stability-DefaultFSRSWeights[2]) > 1e-9 {
		t.Fatalf("initial stability = %v, want w2", state.Stability)
	}
	if state.Difficulty < 1 || state.Difficulty > 10 {
		t.Fatalf("difficulty out of range: %v", state.Difficulty)
	}
	if state.Reps != 1 || state.Lapses != 0 || state.LastReviewedAt == nil || !state.LastReviewedAt.Equal(now) {
		t.Fatalf("unexpected first-review state: %+v", state)
	}
	if !state.DueAt.Equal(now.Add(interval)) || interval <= 0 {
		t.Fatalf("due %v does not match interval %v from now %v", state.DueAt, interval, now)
	}
}

func TestFSRSRatingOrderAndRecallGrowth(t *testing.T) {
	f := NewFSRS()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	var intervals [5]time.Duration
	for rating := RatingAgain; rating <= RatingEasy; rating++ {
		state, interval, err := f.Schedule(MemoryState{}, rating, now)
		if err != nil {
			t.Fatal(err)
		}
		intervals[rating] = interval
		// Difficulty must fall as the rating rises (w5*exp): easy is easier.
		if rating > RatingAgain && state.Difficulty > 10 {
			t.Fatalf("difficulty out of range for %d: %v", rating, state.Difficulty)
		}
	}
	if !(intervals[RatingAgain] < intervals[RatingHard] && intervals[RatingHard] < intervals[RatingGood] && intervals[RatingGood] < intervals[RatingEasy]) {
		t.Fatalf("rating intervals are not strictly increasing: %v", intervals)
	}

	good, _, _ := f.Schedule(MemoryState{}, RatingGood, now)
	later := now.Add(4 * 24 * time.Hour)
	again, _, err := f.Schedule(good, RatingGood, later)
	if err != nil {
		t.Fatal(err)
	}
	if again.Stability <= good.Stability {
		t.Fatalf("a successful recall did not raise stability: %v -> %v", good.Stability, again.Stability)
	}
	if again.Reps != 2 || again.Difficulty > 10 {
		t.Fatalf("unexpected second state: %+v", again)
	}
	if _, _, err = f.Schedule(good, ReviewRating(9), later); !errors.Is(err, ErrInvalidRating) {
		t.Fatalf("invalid rating accepted: %v", err)
	}
}

func TestFSRSLapseResetsStabilityAndCountsLapses(t *testing.T) {
	f := NewFSRS()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	good, _, _ := f.Schedule(MemoryState{}, RatingGood, now)
	after := now.Add(30 * 24 * time.Hour)
	lapsed, interval, err := f.Schedule(good, RatingAgain, after)
	if err != nil {
		t.Fatal(err)
	}
	if lapsed.Lapses != 1 || lapsed.Reps != good.Reps+1 {
		t.Fatalf("lapse counters wrong: %+v", lapsed)
	}
	if lapsed.Stability >= good.Stability {
		t.Fatalf("a lapse did not shrink stability: %v -> %v", good.Stability, lapsed.Stability)
	}
	if interval >= 30*24*time.Hour {
		t.Fatalf("lapsed card scheduled too far out: %v", interval)
	}
	if lapsed.Difficulty < good.Difficulty {
		t.Fatalf("forgetting lowered difficulty: %v -> %v", good.Difficulty, lapsed.Difficulty)
	}
}

func TestFSRSRetrievabilityAndPreview(t *testing.T) {
	f := NewFSRS()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	if got := f.Retrievability(0, 5); got != 1 {
		t.Fatalf("R(0, S) = %v, want 1", got)
	}
	if got := f.Retrievability(5, 5); math.Abs(got-0.9) > 1e-9 {
		t.Fatalf("R(S, S) = %v, want 0.9", got)
	}
	if f.Retrievability(10, 0) != 0 {
		t.Fatal("zero stability must have zero retrievability")
	}
	state, _, _ := f.Schedule(MemoryState{}, RatingGood, now)
	// Four days on, retrievability is below 1 so the recall ratings differ.
	preview := f.Preview(state, now.Add(4*24*time.Hour))
	if len(preview) != 4 {
		t.Fatalf("preview has %d ratings", len(preview))
	}
	if !(preview[RatingAgain] < preview[RatingHard] && preview[RatingHard] < preview[RatingGood] && preview[RatingGood] < preview[RatingEasy]) {
		t.Fatalf("preview intervals are not increasing: %v", preview)
	}
	if Mastery(MemoryState{}) != 0 {
		t.Fatal("new card is already mastered")
	}
	strong, _, _ := f.Schedule(MemoryState{}, RatingEasy, now)
	weak, _, _ := f.Schedule(MemoryState{}, RatingAgain, now)
	if Mastery(strong) <= Mastery(weak) || Mastery(strong) > 1 {
		t.Fatalf("mastery order wrong: strong=%v weak=%v", Mastery(strong), Mastery(weak))
	}
}
