package api

import (
	"encoding/json"
	"testing"

	"chat-agent/internal/courseware"
)

func TestReviewsAPIGradesCardAndSummarises(t *testing.T) {
	s := qqTestServer(t)
	w := surfaceActionRequest(t, s, "GET", "/api/reviews", "")
	if w.Code != 200 {
		t.Fatalf("GET reviews: %d %s", w.Code, w.Body.String())
	}
	var summary courseware.ReviewSummary
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 0 || summary.Items == nil || summary.Mastery != 0 {
		t.Fatalf("unexpected empty summary: %+v", summary)
	}

	w = surfaceActionRequest(t, s, "POST", "/api/reviews/card-abc/grade", `{"rating":3}`)
	if w.Code != 200 {
		t.Fatalf("grade review: %d %s", w.Code, w.Body.String())
	}
	var card courseware.ReviewCard
	if err := json.Unmarshal(w.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.ID != "card-abc" || card.State.Reps != 1 || card.State.Stability <= 0 || card.State.DueAt.IsZero() {
		t.Fatalf("unexpected graded card: %+v", card)
	}

	w = surfaceActionRequest(t, s, "GET", "/api/reviews", "")
	if err := json.Unmarshal(w.Body.Bytes(), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.Total != 1 || summary.Mastery <= 0 || len(summary.Items) != 1 || summary.Items[0].ID != "card-abc" {
		t.Fatalf("summary after grade: %+v", summary)
	}

	w = surfaceActionRequest(t, s, "POST", "/api/reviews/card-abc/grade", `{"rating":9}`)
	if w.Code != 400 {
		t.Fatalf("invalid rating: %d %s", w.Code, w.Body.String())
	}
	w = surfaceActionRequest(t, s, "POST", "/api/reviews/card-abc/grade", `{"rating":1}`)
	if w.Code != 200 {
		t.Fatalf("lapse grade: %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &card); err != nil {
		t.Fatal(err)
	}
	if card.State.Lapses != 1 || card.State.Reps != 2 {
		t.Fatalf("lapse not recorded: %+v", card.State)
	}
}
