package api

import (
	"context"
	"testing"
	"time"

	"chat-agent/internal/retrieval"
)

func TestHybridRankFallsBackToLexicalWithoutEmbedder(t *testing.T) {
	s := qqTestServer(t)
	if s.embedder != nil {
		t.Skip("test server unexpectedly has an embedding endpoint")
	}
	docs := []retrieval.Document{
		{ID: "a", Text: "apple orchard notes", UpdatedAt: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)},
		{ID: "b", Text: "banana bread recipe", UpdatedAt: time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)},
		{ID: "c", Text: "apple pie recipe", UpdatedAt: time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC)},
	}
	ctx := context.Background()
	got := s.hybridRank(ctx, "apple", docs, 2)
	want := retrieval.RankBM25("apple", docs, 2)
	if len(got) != len(want) {
		t.Fatalf("fallback length = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Index != want[i].Index {
			t.Fatalf("fallback order = %v, want %v", got, want)
		}
	}
	recent := s.hybridRank(ctx, "", docs, 3)
	if len(recent) != 3 || recent[0].Index != 2 {
		t.Fatalf("empty query should use recency: %v", recent)
	}
	if got := s.hybridRank(ctx, "apple", docs, 0); len(got) != 0 {
		t.Fatalf("limit 0 returned matches: %v", got)
	}
}
