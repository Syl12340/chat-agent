package retrieval

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BM25 parameters: the classic Robertson/Walker defaults.
const (
	bm25K1 = 1.2
	bm25B  = 0.75
	// RRFK is the usual reciprocal-rank-fusion damping constant (k=60).
	RRFK = 60
)

// bm25Text lowers and bounds a document exactly like Rank always has.
func bm25Text(document Document) string {
	return strings.ToLower(bounded(document.Text, 4096))
}

func bm25WordFrequency(text, word string) int {
	count := 0
	for _, item := range strings.FieldsFunc(text, func(r rune) bool {
		return unicode.Is(unicode.Han, r) || !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '+' || r == '#')
	}) {
		if item == word {
			count++
		}
	}
	return count
}

func bm25TermFrequency(t term, text string, words map[string]bool) int {
	if !t.latin {
		return strings.Count(text, t.text)
	}
	if !words[t.text] {
		return 0
	}
	return bm25WordFrequency(text, t.text)
}

// BM25Scores returns the BM25 relevance of every document for the query, in
// input order. Scores are zero for documents that match no query term.
// Length normalisation uses rune count (a cheap, language-neutral proxy for
// document length); it keeps long rambling notes from outranking compact ones.
func BM25Scores(query string, documents []Document) []float64 {
	scores := make([]float64, len(documents))
	if len(documents) == 0 {
		return scores
	}
	terms := queryTerms(strings.TrimSpace(query))
	if len(terms) == 0 {
		return scores
	}
	texts := make([]string, len(documents))
	words := make([]map[string]bool, len(documents))
	lengths := make([]float64, len(documents))
	total := 0.0
	for i, document := range documents {
		texts[i] = bm25Text(document)
		words[i] = latinWords(texts[i])
		lengths[i] = float64(utf8.RuneCountInString(texts[i]))
		total += lengths[i]
	}
	average := total / float64(len(documents))
	if average <= 0 {
		average = 1
	}
	for _, t := range terms {
		df := 0
		for i := range documents {
			if bm25TermFrequency(t, texts[i], words[i]) > 0 {
				df++
			}
		}
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (float64(len(documents))-float64(df)+0.5)/(float64(df)+0.5))
		for i := range documents {
			tf := bm25TermFrequency(t, texts[i], words[i])
			if tf == 0 {
				continue
			}
			norm := 1 - bm25B + bm25B*lengths[i]/average
			scores[i] += idf * (float64(tf) * (bm25K1 + 1)) / (float64(tf) + bm25K1*norm)
		}
	}
	return scores
}

// rankOrder sorts scored documents by score, then newest, then ID, then index —
// the same deterministic order Rank has always used.
func rankOrder(documents []Document, scores []float64) []Match {
	matches := make([]Match, 0, len(documents))
	for i := range documents {
		if scores[i] > 0 {
			matches = append(matches, Match{Index: i, Score: scores[i]})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if !documents[a.Index].UpdatedAt.Equal(documents[b.Index].UpdatedAt) {
			return documents[a.Index].UpdatedAt.After(documents[b.Index].UpdatedAt)
		}
		if documents[a.Index].ID != documents[b.Index].ID {
			return documents[a.Index].ID < documents[b.Index].ID
		}
		return a.Index < b.Index
	})
	return matches
}

// RankBM25 returns documents with a positive BM25 score, best first.
func RankBM25(query string, documents []Document, limit int) []Match {
	if limit < 1 {
		return []Match{}
	}
	documents = documents[:min(len(documents), 2000)]
	if strings.TrimSpace(query) == "" {
		return []Match{}
	}
	matches := rankOrder(documents, BM25Scores(query, documents))
	return matches[:min(limit, len(matches))]
}

// SemanticRank turns cosine similarities (one per document) into a ranked
// list. Non-positive similarities are treated as "no signal" and omitted.
func SemanticRank(scores []float64) []Match {
	matches := make([]Match, 0, len(scores))
	for i, score := range scores {
		if !math.IsNaN(score) && score > 0 {
			matches = append(matches, Match{Index: i, Score: score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Index < matches[j].Index
	})
	return matches
}

// FuseRRF combines several ranked index lists with reciprocal rank fusion:
// score(d) = Σ 1/(k + rank(d)) over lists that contain d, ranks starting at 1.
// A document found by both lexical and semantic search therefore rises above
// one that is only top of a single list.
func FuseRRF(lists [][]Match, k int) []Match {
	if k <= 0 {
		k = RRFK
	}
	scores := map[int]float64{}
	for _, list := range lists {
		seen := map[int]bool{}
		rank := 0
		for _, match := range list {
			if match.Index < 0 || seen[match.Index] {
				continue
			}
			seen[match.Index] = true
			rank++
			scores[match.Index] += 1 / float64(k+rank)
		}
	}
	out := make([]Match, 0, len(scores))
	for index, score := range scores {
		out = append(out, Match{Index: index, Score: score})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Index < out[j].Index
	})
	return out
}

// RankHybrid fuses BM25 lexical ranking with a semantic ranking (cosine
// similarity per document, supplied by the caller's embedder) using RRF k=60.
// An empty query keeps the management-listing behaviour of Rank; a missing or
// mismatched semantic vector list simply falls back to BM25 ordering.
func RankHybrid(query string, documents []Document, semantic []float64, limit int) []Match {
	if limit < 1 {
		return []Match{}
	}
	documents = documents[:min(len(documents), 2000)]
	query = strings.TrimSpace(query)
	if query == "" {
		return Rank("", documents, limit)
	}
	lists := [][]Match{RankBM25(query, documents, len(documents))}
	if len(semantic) == len(documents) {
		if ranked := SemanticRank(semantic); len(ranked) > 0 {
			lists = append(lists, ranked)
		}
	}
	fused := FuseRRF(lists, RRFK)
	return fused[:min(limit, len(fused))]
}
