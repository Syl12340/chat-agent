package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"chat-agent/internal/courseware"
)

func reviewGradeRequest(t *testing.T, s *Server, path, body, key string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+surfaceTestToken)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestReviewGradeIdempotencyKeyPreventsDoubleGrading(t *testing.T) {
	s := qqTestServer(t)
	path := "/api/reviews/card-idem/grade"

	w := reviewGradeRequest(t, s, path, `{"rating":3}`, "key-1")
	if w.Code != 200 {
		t.Fatalf("first grade: %d %s", w.Code, w.Body.String())
	}
	var first courseware.ReviewCard
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.State.Reps != 1 || w.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("first response: reps=%d header=%q", first.State.Reps, w.Header().Get("Idempotent-Replayed"))
	}

	// Same key, same body: a replay. It must not grade the card a second time.
	w = reviewGradeRequest(t, s, path, `{"rating":3}`, "key-1")
	if w.Code != 200 {
		t.Fatalf("replay: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay header = %q", w.Header().Get("Idempotent-Replayed"))
	}
	var replay courseware.ReviewCard
	if err := json.Unmarshal(w.Body.Bytes(), &replay); err != nil {
		t.Fatal(err)
	}
	if replay.State.Reps != 1 || replay.State.Stability != first.State.Stability {
		t.Fatalf("replay graded again: %+v vs %+v", replay.State, first.State)
	}

	// The same key with a different body is a client mistake, not a replay.
	w = reviewGradeRequest(t, s, path, `{"rating":4}`, "key-1")
	if w.Code != 409 {
		t.Fatalf("key reuse with different body: %d %s", w.Code, w.Body.String())
	}
	// A fresh key grades normally and counts as the second review.
	w = reviewGradeRequest(t, s, path, `{"rating":4}`, "key-2")
	if w.Code != 200 {
		t.Fatalf("second grade: %d %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if first.State.Reps != 2 {
		t.Fatalf("fresh key did not grade: reps=%d", first.State.Reps)
	}
	// A request without the header still works (existing behaviour).
	w = reviewGradeRequest(t, s, path, `{"rating":3}`, "")
	if w.Code != 200 {
		t.Fatalf("no-key grade: %d %s", w.Code, w.Body.String())
	}
}
