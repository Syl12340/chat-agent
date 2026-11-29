package semantic

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Candidate is a document that may be text, a picture, or both.
//
// The platform's multimodal reranker wants either a bare string or an object with
// text and/or a complete image data URL. Keeping that shape here means callers never
// build data URLs themselves.
type Candidate struct {
	Text  string
	Image []byte
}

const maxCandidateBytes = 5 << 20

// Multimodal reports whether a reranker model was configured for pictures.
func (c *Client) Multimodal() bool {
	if c == nil {
		return false
	}
	return strings.TrimSpace(c.multimodalModel) != ""
}

// RerankCandidates reorders mixed text and picture candidates.
//
// It uses the multimodal model even when every candidate happens to be text: mixing
// models inside one ranking would mean scores that are not on the same scale, and the
// endpoint documents that scores from different models must not be compared.
func (c *Client) RerankCandidates(ctx context.Context, query Candidate, documents []Candidate, limit int) ([]int, bool) {
	if c == nil || !c.Multimodal() || len(documents) == 0 || limit <= 0 {
		return nil, false
	}
	if !c.allow() {
		return nil, false
	}
	if len(documents) > maxDocuments {
		documents = documents[:maxDocuments]
	}
	preparedQuery, err := multimodalValue(query)
	if err != nil {
		c.record(false)
		return nil, false
	}
	prepared := make([]any, 0, len(documents))
	for _, document := range documents {
		value, err := multimodalValue(document)
		if err != nil {
			c.record(false)
			return nil, false
		}
		prepared = append(prepared, value)
	}
	payload := map[string]any{
		"model":            c.multimodalModel,
		"query":            preparedQuery,
		"documents":        prepared,
		"top_n":            min(limit, len(prepared)),
		"return_documents": false,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+c.key)
	response, err := c.http.Do(request)
	if err != nil {
		c.record(false)
		return nil, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		c.record(false)
		return nil, false
	}
	var parsed struct {
		Results []rerankResult `json:"results"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&parsed) != nil || len(parsed.Results) == 0 {
		c.record(false)
		return nil, false
	}
	ordered := make([]int, 0, len(parsed.Results))
	seen := map[int]bool{}
	for _, result := range parsed.Results {
		if result.Index < 0 || result.Index >= len(documents) || seen[result.Index] {
			c.record(false)
			return nil, false
		}
		seen[result.Index] = true
		ordered = append(ordered, result.Index)
	}
	if len(ordered) == 0 {
		c.record(false)
		return nil, false
	}
	c.record(true)
	return ordered, true
}

// multimodalValue turns a candidate into the string or object the endpoint expects.
func multimodalValue(candidate Candidate) (any, error) {
	text := strings.TrimSpace(candidate.Text)
	if len(candidate.Image) == 0 {
		if text == "" {
			return nil, errors.New("empty candidate")
		}
		return boundText(text, 4096), nil
	}
	if len(candidate.Image) > maxCandidateBytes {
		return nil, errors.New("candidate image too large")
	}
	mime, ok := sniffImage(candidate.Image)
	if !ok {
		return nil, errors.New("candidate is not a PNG or JPEG")
	}
	image := "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(candidate.Image)
	if text == "" {
		return map[string]string{"image": image}, nil
	}
	return map[string]string{"text": boundText(text, 4096), "image": image}, nil
}

func sniffImage(data []byte) (string, bool) {
	switch {
	case len(data) > 8 && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png", true
	case len(data) > 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		return "image/jpeg", true
	}
	return "", false
}
