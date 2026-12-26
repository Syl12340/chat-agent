package api

import (
	"context"
	"strings"

	"chat-agent/internal/embedding"
	"chat-agent/internal/retrieval"
)

// hybridRecallDocs is how many documents one query embeds. Recall candidates
// are short lists; bounding the batch keeps a chat turn from paying for an
// unbounded embedding request.
const hybridRecallDocs = 32

// hybridRank fuses BM25 with embedding similarity when the deployment has an
// embedding endpoint configured. Embedding failures (network, quota, shape)
// silently fall back to the lexical ranking: hybrid recall is an improvement,
// never a new way for a chat turn to fail.
func (s *Server) hybridRank(ctx context.Context, query string, docs []retrieval.Document, limit int) []retrieval.Match {
	if limit < 1 {
		return []retrieval.Match{}
	}
	if strings.TrimSpace(query) == "" {
		return retrieval.Rank(query, docs, limit)
	}
	lexical := retrieval.RankBM25(query, docs, limit)
	if s.embedder == nil || !s.embedder.Enabled() || len(docs) == 0 || len(docs) > hybridRecallDocs {
		return lexical
	}
	inputs := make([]embedding.Input, 0, len(docs)+1)
	inputs = append(inputs, embedding.Input{Text: query})
	for _, doc := range docs {
		inputs = append(inputs, embedding.Input{Text: doc.Text})
	}
	vectors, err := s.embedder.Embed(ctx, inputs)
	if err != nil || len(vectors) != len(inputs) {
		return lexical
	}
	semantic := make([]float64, len(docs))
	for i := range docs {
		if similarity, ok := embedding.Cosine(vectors[0], vectors[i+1]); ok {
			semantic[i] = similarity
		}
	}
	return retrieval.RankHybrid(query, docs, semantic, limit)
}
