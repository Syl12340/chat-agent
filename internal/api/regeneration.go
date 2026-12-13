package api

import (
	"errors"
	"strings"

	"chat-agent/internal/probe"
)

const regeneratePrefix = "regenerate-"

type regeneration struct {
	root, anchor string
	start, end   int
	hashes       map[string]string
}

var errStaleQuestion = errors.New("原问题已变化或无法重新生成，请刷新会话")

// Rebuild only user-authored input in the committed range. A batch may
// contain several questions and supplements separated by tool responses.
func (s *Server) originalQuestion(id string, messages []probe.Message, source *regeneration) (string, []string, error) {
	t, err := s.turns.Get(id, source.root)
	if err != nil || t.Status != "completed" || t.Origin.Kind != "" || t.BatchID != t.ID ||
		t.StartIndex < 0 || t.EndIndex <= t.StartIndex || t.EndIndex > len(messages) ||
		source.anchor == "" || messages[t.StartIndex].ID != source.anchor || messages[t.StartIndex].Role != "user" ||
		strings.HasPrefix(t.ID, recoveryRequestPrefix) {
		return "", nil, errStaleQuestion
	}
	source.start, source.end = t.StartIndex, t.EndIndex
	source.hashes = make(map[string]string)
	var parts, ids []string
	for _, msg := range messages[t.StartIndex:t.EndIndex] {
		if msg.Role != "user" {
			continue
		}
		if msg.Origin != "" && msg.Origin != "supplement" {
			return "", nil, errStaleQuestion
		}
		if msg.Content != "" {
			parts = append(parts, msg.Content)
		}
		for _, img := range msg.Images {
			if _, ok := source.hashes[img.ID]; !ok {
				source.hashes[img.ID] = img.SHA256
				ids = append(ids, img.ID)
			}
		}
	}
	question := strings.Join(parts, "\n\n")
	if len(question) > 64<<10 || len(ids) > 3 || (len(ids) == 0 && strings.TrimSpace(question) == "") {
		return "", nil, errors.New("原问题及补充超出单次提交范围，请手动选择内容")
	}
	return question, ids, nil
}
