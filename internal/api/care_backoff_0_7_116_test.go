package api

import (
	"testing"
	"time"

	"chat-agent/internal/companion"
)

func careTestItem(at time.Time, status string) companion.CareItem {
	index := 1
	return companion.CareItem{Status: status, Content: "关心", SessionID: "s1", MessageIndex: &index, CreatedAt: at, AttemptedAt: &at}
}

func TestCareUnansweredBackoffStepsToPause(t *testing.T) {
	cases := []struct{ unanswered, want int }{{0, 1}, {1, 1}, {2, 2}, {3, 4}, {4, 0}, {9, 0}}
	for _, tc := range cases {
		if got := careUnansweredBackoff(tc.unanswered); got != tc.want {
			t.Errorf("careUnansweredBackoff(%d) = %d, want %d", tc.unanswered, got, tc.want)
		}
	}
}

func TestCareUnansweredStreakStopsAtFirstAnswer(t *testing.T) {
	now := time.Now().UTC()
	base := now.Add(-time.Hour)
	items := []companion.CareItem{
		careTestItem(base.Add(50*time.Minute), "ready"),
		careTestItem(base.Add(40*time.Minute), "seen"),
		careTestItem(base.Add(30*time.Minute), "ready"),
		careTestItem(base.Add(20*time.Minute), "ready"),
	}
	if got := careUnansweredStreakWith(items, now, func(companion.CareItem) bool { return false }); got != 4 {
		t.Fatalf("all-unanswered streak = %d, want 4", got)
	}
	answeredAt := base.Add(40 * time.Minute)
	if got := careUnansweredStreakWith(items, now, func(item companion.CareItem) bool {
		return item.AttemptedAt.Equal(answeredAt)
	}); got != 1 {
		t.Fatalf("streak after an answered row = %d, want 1", got)
	}
	// A row that never reached the chat is not evidence of being ignored.
	items[0].Status = "skipped"
	if got := careUnansweredStreakWith(items, now, func(companion.CareItem) bool { return false }); got != 3 {
		t.Fatalf("skipped row counted: streak = %d, want 3", got)
	}
	// Rows older than the streak window stop the count instead of accumulating forever.
	stale := []companion.CareItem{careTestItem(now.Add(-10*24*time.Hour), "ready")}
	if got := careUnansweredStreakWith(stale, now, func(companion.CareItem) bool { return false }); got != 0 {
		t.Fatalf("stale row counted: streak = %d", got)
	}
}

func TestCareBackoffPendingRespectsMinimumInterval(t *testing.T) {
	s := qqTestServer(t)
	settings, err := s.life.Settings("companion")
	if err != nil {
		t.Fatal(err)
	}
	settings.MinIntervalMinutes = 15
	if _, err = s.life.SetSettings("companion", settings); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	recent := now.Add(-10 * time.Minute)
	history := []companion.CareItem{careTestItem(recent, "ready")}
	if !s.careBackoffPending("companion", history, 2, now) {
		t.Fatal("2x backoff should still be pending 10 minutes after a 15 minute interval")
	}
	if s.careBackoffPending("companion", history, 1, now) {
		t.Fatal("1x backoff should not delay")
	}
	older := now.Add(-35 * time.Minute)
	history[0] = careTestItem(older, "ready")
	if s.careBackoffPending("companion", history, 2, now) {
		t.Fatal("2x backoff should have elapsed after 30 minutes")
	}
	if !s.careBackoffPending("companion", history, 4, now) {
		t.Fatal("4x backoff should still wait for 60 minutes")
	}
}
