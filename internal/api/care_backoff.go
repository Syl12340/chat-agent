package api

import (
	"time"

	"chat-agent/internal/companion"
)

// careUnansweredStreakWindow is how far back consecutive unanswered check-ins
// still count toward the backoff. A week of silence is enough to reach the
// pause; older history is a different chapter.
const careUnansweredStreakWindow = 7 * 24 * time.Hour

// careUnansweredBackoff maps consecutive unanswered check-ins to the wait
// multiplier: 1x, 2x, 4x, then 0 meaning pause automatic check-ins until the
// person speaks again.
func careUnansweredBackoff(unanswered int) int {
	switch {
	case unanswered <= 1:
		return 1
	case unanswered == 2:
		return 2
	case unanswered == 3:
		return 4
	default:
		return 0
	}
}

// careAnswered reports whether the person said anything in the conversation
// after that check-in landed.
func (s *Server) careAnswered(role string, item companion.CareItem) bool {
	if item.MessageIndex == nil {
		return false
	}
	sess, err := s.session(item.SessionID)
	if err != nil || sess.RoleID() != role {
		return false
	}
	messages := sess.Messages()
	index := *item.MessageIndex
	if index < 0 || index >= len(messages) {
		return false
	}
	return answeredAfter(messages, index)
}

// careUnansweredStreakWith counts, newest first, recent delivered check-ins
// that never got a reply. It stops at the first answered one and caps the count.
// history is expected newest first (the caller already sorts it that way).
func careUnansweredStreakWith(history []companion.CareItem, now time.Time, answered func(companion.CareItem) bool) int {
	count := 0
	for _, item := range history {
		if item.Content == "" || item.SessionID == "" || item.MessageIndex == nil {
			continue
		}
		if item.Status != "ready" && item.Status != "seen" && item.Status != "delivering" {
			continue
		}
		at := item.CreatedAt
		if item.AttemptedAt != nil {
			at = *item.AttemptedAt
		}
		if now.Sub(at) > careUnansweredStreakWindow {
			break
		}
		if answered(item) {
			break
		}
		count++
		if count >= 4 {
			break
		}
	}
	return count
}

// careUnansweredStreak counts this role's consecutive unanswered check-ins.
func (s *Server) careUnansweredStreak(role string, history []companion.CareItem, now time.Time) int {
	return careUnansweredStreakWith(history, now, func(item companion.CareItem) bool {
		return s.careAnswered(role, item)
	})
}

// lastDeliveredCheckInAt is the moment the most recent check-in reached its
// conversation, which is where the backed-off wait starts from.
func lastDeliveredCheckInAt(history []companion.CareItem) (time.Time, bool) {
	var last time.Time
	found := false
	for _, item := range history {
		if item.Content == "" || item.SessionID == "" || item.MessageIndex == nil {
			continue
		}
		if item.Status != "ready" && item.Status != "seen" && item.Status != "delivering" {
			continue
		}
		at := item.CreatedAt
		if item.AttemptedAt != nil {
			at = *item.AttemptedAt
		}
		if !found || at.After(last) {
			last, found = at, true
		}
	}
	return last, found
}

// careBackoffPending reports whether the backed-off wait (minimum interval ×
// factor) since the last delivered check-in has not elapsed yet.
func (s *Server) careBackoffPending(role string, history []companion.CareItem, factor int, now time.Time) bool {
	if factor <= 1 {
		return false
	}
	settings, err := s.life.Settings(role)
	if err != nil {
		return true
	}
	base := time.Duration(settings.MinIntervalMinutes) * time.Minute
	if base <= 0 {
		return false
	}
	last, ok := lastDeliveredCheckInAt(history)
	if !ok {
		return false
	}
	return now.Sub(last) < base*time.Duration(factor)
}
