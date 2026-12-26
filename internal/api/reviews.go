package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"chat-agent/internal/courseware"
	"chat-agent/internal/sqlstore"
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
//
// An optional Idempotency-Key makes a retried POST harmless. The first call
// grades the card and records a receipt in the SQLite store; a replay with the
// same key and body returns the current card (marked by Idempotent-Replayed)
// without grading twice; reusing the key for a different body is a conflict.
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
	if input.Rating < 1 || input.Rating > 4 {
		fail(w, http.StatusBadRequest, "复习评级需为 1–4")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	receiptRecorded, receiptKey := false, ""
	if key != "" {
		if len(key) > 120 {
			fail(w, http.StatusBadRequest, "幂等键过长")
			return
		}
		payload := fmt.Sprintf("%s|%d", id, input.Rating)
		receiptKey = "review-grade:" + role + ":" + key
		receipt, created, err := s.sqlite.RecordReceipt(r.Context(), receiptKey, "review-grade", payload, "review grade")
		if err != nil {
			if errors.Is(err, sqlstore.ErrReceiptKindDrift) || errors.Is(err, sqlstore.ErrInvalidKey) {
				fail(w, http.StatusBadRequest, "幂等键无效")
				return
			}
			fail(w, http.StatusServiceUnavailable, "幂等记录暂时无法保存")
			return
		}
		if !created {
			if receipt.Payload != payload {
				fail(w, http.StatusConflict, "同一幂等键对应了不同的评级请求")
				return
			}
			card, exists := s.reviews.Card(role, id)
			if !exists {
				fail(w, http.StatusNotFound, "复习卡片不存在")
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			writeJSON(w, http.StatusOK, card)
			return
		}
		receiptRecorded = true
	}
	card, err := s.reviews.Grade(role, id, "", "", "", courseware.ReviewRating(input.Rating), time.Now())
	if err != nil {
		// The idempotency key was reserved before the review write. If that
		// write fails, release the key again: otherwise the client's retry
		// would be answered from a receipt that never produced a grade.
		if receiptRecorded {
			if cleanupErr := s.sqlite.DeleteReceipt(r.Context(), "review-grade", receiptKey); cleanupErr != nil {
				log.Printf("review grade: idempotency receipt rollback failed for %s: %v", receiptKey, cleanupErr)
			}
		}
		if errors.Is(err, courseware.ErrReviewInvalid) {
			fail(w, http.StatusBadRequest, "复习评级需为 1–4")
			return
		}
		fail(w, http.StatusInternalServerError, "复习进度暂时无法保存")
		return
	}
	writeJSON(w, http.StatusOK, card)
}
