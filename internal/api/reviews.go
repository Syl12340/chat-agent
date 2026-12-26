package api

import (
	"errors"
	"net/http"
	"time"

	"chat-agent/internal/courseware"
)

// listReviews is the courseware dashboard feed: today's due count, mastery and
// the cards themselves (most urgent first).
func (s *Server) listReviews(w http.ResponseWriter, r *http.Request) {
	role, ok := s.memoryRole(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.reviews.Summary(role, time.Now(), s.location))
}

// gradeReview lets the learner rate a card directly (again/hard/good/easy),
// the same FSRS path a quiz answer takes.
func (s *Server) gradeReview(w http.ResponseWriter, r *http.Request) {
	role, ok := s.memoryRole(w, r)
	if !ok {
		return
	}
	var input struct {
		Rating int `json:"rating"`
	}
	if !decodeInput(w, r, &input) {
		return
	}
	id := r.PathValue("id")
	if id == "" || len(id) > 128 {
		fail(w, http.StatusBadRequest, "复习卡片无效")
		return
	}
	card, err := s.reviews.Grade(role, id, "", "", "", courseware.ReviewRating(input.Rating), time.Now())
	if err != nil {
		if errors.Is(err, courseware.ErrReviewInvalid) {
			fail(w, http.StatusBadRequest, "复习评级需为 1–4")
			return
		}
		fail(w, http.StatusServiceUnavailable, "复习进度暂时无法保存")
		return
	}
	writeJSON(w, http.StatusOK, card)
}
