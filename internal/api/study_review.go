package api

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"chat-agent/internal/courseware"
	"chat-agent/internal/presentation"
)

func (s *Server) gradeStudyReview(w http.ResponseWriter, r *http.Request) {
	sessionID, roleID, ok := s.surfaceSession(w, r)
	if !ok {
		return
	}
	var input struct {
		Revision int    `json:"revision"`
		Option   string `json:"option"`
	}
	if !decodeInput(w, r, &input) {
		return
	}
	s.mu.Lock()
	doc, err := s.surfaceStore().load(sessionID, roleID)
	s.mu.Unlock()
	if err != nil {
		surfaceFailure(w, err)
		return
	}
	for _, item := range doc.Items {
		if item.ID != r.PathValue("surface") {
			continue
		}
		if item.Revision != input.Revision {
			surfaceFailure(w, errSurfaceConflict)
			return
		}
		review, quiz := item.View.Review, item.View.ReviewQuiz()
		if review == nil || quiz == nil || !presentation.QuizOption(quiz, input.Option) {
			fail(w, 400, "练习选项无效")
			return
		}
		// Validate the quoted source before looking at the answer. A deleted or
		// changed courseware must answer the same way for a right and a wrong pick.
		source, _, ref, err := s.courseware.Read(roleID, review.DocumentID, "", review.Start, review.End-review.Start)
		if err != nil || source.Revision != review.Revision || source.SHA256 != review.SHA256 || ref.Start != review.Start || ref.End != review.End {
			fail(w, 409, "课件原文已经变化，请重新生成练习")
			return
		}
		digest := sha256.Sum256([]byte(sessionID + "\x00" + item.ID + "\x00" + strconv.Itoa(item.Revision)))
		reviewKey := fmt.Sprintf("quiz-%x", digest[:16])
		// The FSRS card spans revisions: the same surface keeps its memory
		// state when a question is regenerated.
		now := time.Now().In(s.location)
		cardDigest := sha256.Sum256([]byte(sessionID + "\x00" + item.ID))
		cardID := fmt.Sprintf("card-%x", cardDigest[:8])
		rating := courseware.RatingGood
		if review.CorrectOption != input.Option {
			rating = courseware.RatingAgain
		}
		card, cardErr := s.reviews.Grade(roleID, cardID, review.DocumentID, item.View.Title, sessionID, rating, now)
		if cardErr != nil {
			fail(w, 503, "复习进度暂时无法保存")
			return
		}
		if review.CorrectOption == input.Option {
			corrected := false
			if items, listErr := s.tasks.List(roleID, "reminder"); listErr == nil {
				for _, task := range items {
					if task.Key == reviewKey {
						corrected = true
						break
					}
				}
			}
			writeJSON(w, 200, map[string]any{"correct": true, "corrected": corrected, "option": input.Option, "revision": input.Revision, "next_due": card.State.DueAt, "stability": card.State.Stability})
			return
		}
		due := now.AddDate(0, 0, 1)
		task, _, _, err := s.tasks.AddWithReceipt(roleID, "reminder", "复习错题 · "+item.View.Title, reviewKey,
			fmt.Sprintf("%x", digest), "study_review", "study_review", sessionID, &due, now)
		if err != nil {
			taskFailure(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"correct": false, "review_due": task.DueAt, "option": input.Option, "revision": input.Revision, "next_due": card.State.DueAt, "stability": card.State.Stability})
		return
	}
	surfaceFailure(w, errSurfaceMissing)
}
