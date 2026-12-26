package api

import (
	"encoding/json"
	"testing"

	"chat-agent/internal/courseware"
)

func TestGradeReviewRollsBackReceiptOnStoreError(t *testing.T) {
	s := qqTestServer(t)
	path := "/api/reviews/card-rollback/grade"

	// Make the business write fail: a closed review store rejects Grade.
	s.reviews.Close()
	w := reviewGradeRequest(t, s, path, `{"rating":3}`, "key-rollback")
	if w.Code != 500 {
		t.Fatalf("failed grade: %d %s", w.Code, w.Body.String())
	}

	// The failed request must have released its idempotency key: the same key
	// retried against a working store grades the card instead of being
	// answered as a replay of a grade that never happened.
	fresh, err := courseware.OpenReviews(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.reviews = fresh
	w = reviewGradeRequest(t, s, path, `{"rating":3}`, "key-rollback")
	if w.Code != 200 || w.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("retry after rollback: %d replayed=%q %s", w.Code, w.Header().Get("Idempotent-Replayed"), w.Body.String())
	}
	var card courseware.ReviewCard
	if err := json.Unmarshal(w.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.ID != "card-rollback" || card.State.Reps != 1 {
		t.Fatalf("retry did not grade the card: %+v", card)
	}

	// Now that the grade succeeded, the key really is consumed.
	w = reviewGradeRequest(t, s, path, `{"rating":3}`, "key-rollback")
	if w.Code != 200 || w.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay after successful retry: %d replayed=%q", w.Code, w.Header().Get("Idempotent-Replayed"))
	}
}
