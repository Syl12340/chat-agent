package courseware

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ReviewCard is one study item tracked by FSRS. It is created the first time a
// learner answers that quiz surface; the same surface keeps the same card
// across revisions so progress is not lost when a question is regenerated.
type ReviewCard struct {
	ID         string      `json:"id"`
	RoleID     string      `json:"role_id"`
	DocumentID string      `json:"document_id,omitempty"`
	SessionID  string      `json:"session_id,omitempty"`
	Title      string      `json:"title,omitempty"`
	State      MemoryState `json:"state"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

// ReviewSummary is what the courseware dashboard shows: how much is waiting
// today and how well the role knows its material.
type ReviewSummary struct {
	RoleID   string       `json:"role_id"`
	Total    int          `json:"total"`
	Due      int          `json:"due"`
	TodayDue int          `json:"today_due"`
	Mastered int          `json:"mastered"`
	Mastery  float64      `json:"mastery"`
	Items    []ReviewCard `json:"items"`
}

var (
	ErrReviewInvalid = errors.New("review input invalid")
	ErrReviewClosed  = errors.New("review store closed")
)

// ReviewStore keeps review cards in reviews.json; the map key is role + id.
type ReviewStore struct {
	mu     sync.Mutex
	path   string
	items  map[string]ReviewCard
	closed bool
}

func reviewKey(role, id string) string { return role + "\x00" + id }

type reviewFile struct {
	Version int                   `json:"version"`
	Items   map[string]ReviewCard `json:"items"`
}

func OpenReviews(dir string) (*ReviewStore, error) {
	store := &ReviewStore{path: filepath.Join(dir, "reviews.json"), items: map[string]ReviewCard{}}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, err
	}
	var file reviewFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != 1 {
		return nil, errors.New("invalid review store file")
	}
	for _, card := range file.Items {
		if card.ID == "" || card.RoleID == "" || card.State.Stability <= 0 || card.State.Difficulty <= 0 {
			return nil, errors.New("invalid review card")
		}
		store.items[reviewKey(card.RoleID, card.ID)] = card
	}
	return store, nil
}

func (s *ReviewStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *ReviewStore) saveLocked() error {
	encoded, err := json.Marshal(reviewFile{Version: 1, Items: s.items})
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	temp := s.path + ".tmp"
	if err = os.WriteFile(temp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(temp, s.path)
}

// Grade records one answer with an FSRS rating and returns the updated card.
func (s *ReviewStore) Grade(role, id, documentID, title, sessionID string, rating ReviewRating, now time.Time) (ReviewCard, error) {
	role, id = strings.TrimSpace(role), strings.TrimSpace(id)
	if role == "" || id == "" || len(id) > 128 || rating < RatingAgain || rating > RatingEasy {
		return ReviewCard{}, ErrReviewInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ReviewCard{}, ErrReviewClosed
	}
	key := reviewKey(role, id)
	previous, exists := s.items[key]
	next := previous
	if !exists {
		next = ReviewCard{ID: id, RoleID: role, CreatedAt: now.UTC()}
	}
	if documentID != "" {
		next.DocumentID = documentID
	}
	if title != "" {
		next.Title = title
	}
	if sessionID != "" {
		next.SessionID = sessionID
	}
	state, _, err := NewFSRS().Schedule(previous.State, rating, now)
	if err != nil {
		return ReviewCard{}, err
	}
	next.State = state
	next.UpdatedAt = now.UTC()
	s.items[key] = next
	if err := s.saveLocked(); err != nil {
		if exists {
			s.items[key] = previous
		} else {
			delete(s.items, key)
		}
		return ReviewCard{}, err
	}
	return next, nil
}

// Card reads one review card by id.
func (s *ReviewStore) Card(role, id string) (ReviewCard, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	card, ok := s.items[reviewKey(role, id)]
	return card, ok
}

// Cards lists a role's review cards, most urgent first.
func (s *ReviewStore) Cards(role string) []ReviewCard {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReviewCard, 0)
	for _, card := range s.items {
		if card.RoleID == role {
			out = append(out, card)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].State.DueAt.Equal(out[j].State.DueAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].State.DueAt.Before(out[j].State.DueAt)
	})
	return out
}

// Summary aggregates a role's review state for the dashboard. "Today" is the
// local calendar day in loc, matching when the learner sees the page.
func (s *ReviewStore) Summary(role string, now time.Time, loc *time.Location) ReviewSummary {
	cards := s.Cards(role)
	summary := ReviewSummary{RoleID: role, Total: len(cards), Items: cards}
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	tomorrow := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, loc)
	totalMastery := 0.0
	for _, card := range cards {
		if !card.State.DueAt.After(now) {
			summary.Due++
		}
		if card.State.DueAt.Before(tomorrow) {
			summary.TodayDue++
		}
		totalMastery += Mastery(card.State)
		if Mastery(card.State) >= 0.8 {
			summary.Mastered++
		}
	}
	if len(cards) > 0 {
		summary.Mastery = totalMastery / float64(len(cards))
	}
	return summary
}
