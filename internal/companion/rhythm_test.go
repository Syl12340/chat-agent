package companion

import (
	"errors"
	"testing"
	"time"
)

func TestRhythmStoreRoundTripRevisionAndReset(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenRhythm(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Get("s1"); ok {
		t.Fatal("fresh store already has an override")
	}
	on, two := true, 2
	saved, err := store.Set("s1", 0, SessionRhythm{Proactive: &on, MaxBubbles: &two, QuietStart: "22:00", QuietEnd: "08:00", Stickers: &on})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 1 || saved.SessionID != "s1" || saved.UpdatedAt == nil {
		t.Fatalf("unexpected saved record: %+v", saved)
	}
	if _, err = store.Set("s1", 0, SessionRhythm{}); !errors.Is(err, ErrRhythmConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	five := 5
	if _, err = store.Set("s1", 1, SessionRhythm{MaxBubbles: &five}); !errors.Is(err, ErrRhythmInvalid) {
		t.Fatalf("max bubbles 5 accepted: %v", err)
	}
	if _, err = store.Set("s1", 1, SessionRhythm{QuietStart: "22:00"}); !errors.Is(err, ErrRhythmInvalid) {
		t.Fatalf("half a quiet window accepted: %v", err)
	}
	reopened, err := OpenRhythm(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := reopened.Get("s1")
	if !ok || got.Revision != 1 || got.MaxBubbles == nil || *got.MaxBubbles != 2 || got.QuietEnd != "08:00" {
		t.Fatalf("override did not survive reopen: %+v ok=%v", got, ok)
	}
	if err = reopened.Reset("s1", 0); !errors.Is(err, ErrRhythmConflict) {
		t.Fatalf("reset accepted a stale revision: %v", err)
	}
	if err = reopened.Reset("s1", 1); err != nil {
		t.Fatal(err)
	}
	if _, ok = reopened.Get("s1"); ok {
		t.Fatal("override still there after reset")
	}
	after, err := OpenRhythm(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok = after.Get("s1"); ok {
		t.Fatal("reset was not persisted")
	}
}

func TestQuietWindowContainsWrapsOverMidnight(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, loc) }
	cases := []struct {
		start, end string
		when       time.Time
		want       bool
	}{
		{"22:00", "08:00", at(23, 0), true},
		{"22:00", "08:00", at(7, 59), true},
		{"22:00", "08:00", at(8, 0), false},
		{"22:00", "08:00", at(21, 59), false},
		{"12:00", "14:00", at(13, 0), true},
		{"12:00", "14:00", at(14, 0), false},
		{"22:00", "08:00", at(0, 0), true},
	}
	for _, tc := range cases {
		if got := QuietWindowContains(tc.start, tc.end, tc.when, loc); got != tc.want {
			t.Errorf("QuietWindowContains(%s, %s, %s) = %v, want %v", tc.start, tc.end, tc.when.Format("15:04"), got, tc.want)
		}
	}
	if QuietWindowContains("00:00", "00:00", at(3, 0), loc) {
		t.Error("an empty quiet window must never match")
	}
}
