package retrieval

import (
	"math"
	"testing"
	"time"
)

func timeAt(hour int) time.Time {
	return time.Date(2026, 12, 26, hour, 0, 0, 0, time.UTC)
}

func TestBM25SaturatesTermFrequencyAndNormalisesLength(t *testing.T) {
	// Same length: three occurrences must beat one, but by less than 3x.
	docs := []Document{{ID: "a", Text: "apple apple apple"}, {ID: "b", Text: "apple x x"}}
	scores := BM25Scores("apple", docs)
	if !(scores[0] > scores[1]) {
		t.Fatalf("more occurrences did not score higher: %v", scores)
	}
	if scores[0] >= 3*scores[1] {
		t.Fatalf("term frequency is not saturated: %v", scores)
	}
	// Same term frequency: the shorter document wins after length normalisation.
	short := []Document{{ID: "s", Text: "apple"}, {ID: "l", Text: "apple " + "banana orange grape melon peach lemon plum pear"}}
	s := BM25Scores("apple", short)
	if !(s[0] > s[1]) {
		t.Fatalf("length normalisation did not favour the short document: %v", s)
	}
	// A term matching no document contributes nothing.
	if got := BM25Scores("nonexistent", docs); got[0] != 0 || got[1] != 0 {
		t.Fatalf("unmatched query scored: %v", got)
	}
}

func TestRankBM25ContractAndEmptyQueryRecency(t *testing.T) {
	docs := []Document{
		{ID: "a", Text: "the weather is nice today", UpdatedAt: timeAt(1)},
		{ID: "b", Text: "机器学习笔记", UpdatedAt: timeAt(3)},
		{ID: "c", Text: "机器学习 复习 机器学习", UpdatedAt: timeAt(2)},
	}
	matches := RankBM25("机器学习", docs, 10)
	if len(matches) != 2 {
		t.Fatalf("matches = %v, want the two notes", matches)
	}
	if matches[0].Index != 2 {
		t.Fatalf("repeated-term note should rank first: %v", matches)
	}
	if got := RankBM25("zzzz", docs, 10); len(got) != 0 {
		t.Fatalf("unmatched query returned matches: %v", got)
	}
	if got := RankBM25("", docs, 10); len(got) != 0 {
		t.Fatalf("RankBM25 has no recency fallback: %v", got)
	}
	// Rank keeps its management-listing behaviour for an empty query.
	recent := Rank("", docs, 3)
	if len(recent) != 3 || recent[0].Index != 1 || recent[1].Index != 2 || recent[2].Index != 0 {
		t.Fatalf("empty query should list recent documents first: %v", recent)
	}
}

func TestFuseRRFRewardsDocumentsFoundByBothLists(t *testing.T) {
	lexical := []Match{{Index: 10}, {Index: 11}, {Index: 12}}
	semantic := []Match{{Index: 20}, {Index: 11}}
	fused := FuseRRF([][]Match{lexical, semantic}, RRFK)
	if len(fused) != 4 || fused[0].Index != 11 {
		t.Fatalf("fused = %v, want index 11 first", fused)
	}
	want := 1.0/float64(RRFK+2) + 1.0/float64(RRFK+2)
	if math.Abs(fused[0].Score-want) > 1e-12 {
		t.Fatalf("rrf score = %v, want %v", fused[0].Score, want)
	}
	if fused[1].Index != 10 || fused[2].Index != 20 {
		t.Fatalf("ties should resolve by index: %v", fused)
	}
	// k defaults to 60 and a repeated index inside one list only counts once.
	singleA := []Match{{Index: 1}}
	singleB := []Match{{Index: 1}}
	dup := FuseRRF([][]Match{singleA, singleB}, 0)
	if math.Abs(dup[0].Score-2.0/61) > 1e-12 {
		t.Fatalf("default k or duplicate handling wrong: %v", dup[0].Score)
	}
	duplicate := []Match{{Index: 1}, {Index: 1}}
	once := FuseRRF([][]Match{duplicate}, RRFK)
	if len(once) != 1 || math.Abs(once[0].Score-1.0/61) > 1e-12 {
		t.Fatalf("duplicate index counted twice: %v", once)
	}
}

func TestSemanticRankAndHybridFusion(t *testing.T) {
	ranked := SemanticRank([]float64{0.1, 0.9, -0.4, 0.5})
	if len(ranked) != 3 || ranked[0].Index != 1 || ranked[1].Index != 3 || ranked[2].Index != 0 {
		t.Fatalf("semantic ranking = %v", ranked)
	}
	docs := []Document{
		{ID: "0", Text: "apple orchard notes", UpdatedAt: timeAt(4)},
		{ID: "1", Text: "banana bread recipe", UpdatedAt: timeAt(3)},
		{ID: "2", Text: "apple pie recipe", UpdatedAt: timeAt(2)},
		{ID: "3", Text: "fruit salad", UpdatedAt: timeAt(1)},
	}
	semantic := []float64{0.1, 0.9, 0.2, 0.5}
	hybrid := RankHybrid("apple", docs, semantic, 2)
	if len(hybrid) != 2 || hybrid[0].Index != 2 || hybrid[1].Index != 0 {
		t.Fatalf("hybrid top-2 = %v, want the lexical+semantic overlap then the lexical match", hybrid)
	}
	full := RankHybrid("apple", docs, semantic, 10)
	foundSemanticOnly := false
	for _, match := range full {
		if match.Index == 1 {
			foundSemanticOnly = true
		}
	}
	if !foundSemanticOnly {
		t.Fatalf("semantic-only match missing from the fused list: %v", full)
	}
	lexicalOnly := RankHybrid("apple", docs, nil, 10)
	want := RankBM25("apple", docs, 10)
	if len(lexicalOnly) != len(want) || lexicalOnly[0].Index != want[0].Index {
		t.Fatalf("nil semantic scores should fall back to BM25: %v vs %v", lexicalOnly, want)
	}
	if got := RankHybrid("", docs, nil, 2); len(got) != 2 || got[0].Index != 0 {
		t.Fatalf("empty query should use recency via Rank: %v", got)
	}
}
