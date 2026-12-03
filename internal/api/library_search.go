package api

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

type libraryMatch struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	RoleID  string `json:"role_id"`
	Title   string `json:"title"`
	Excerpt string `json:"excerpt,omitempty"`
	Anchor  string `json:"anchor,omitempty"`
	Offset  int    `json:"offset,omitempty"`
}

func searchExcerpt(text, query string) string {
	text = strings.Join(strings.Fields(text), " ")
	lower := strings.ToLower(text)
	at := strings.Index(lower, query)
	if at < 0 {
		return ""
	}
	// Case folding can change byte length. Apply offsets to the folded text
	// only when the original and folded string use the same byte length.
	if len(text) != len(lower) {
		at = 0
	}
	start, end := max(0, at-70), min(len(text), at+len(query)+140)
	for start > 0 && !utf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end++
	}
	result := text[start:end]
	if start > 0 {
		result = "…" + result
	}
	if end < len(text) {
		result += "…"
	}
	return result
}

func (s *Server) librarySearch(w http.ResponseWriter, r *http.Request) {
	query := strings.ToLower(strings.Join(strings.Fields(r.URL.Query().Get("q")), " "))
	if query == "" || len(query) > 240 {
		fail(w, 400, "请输入 240 字节以内的搜索词")
		return
	}
	ctx := r.Context()
	entries, err := s.runtime.Entries()
	roles, rolesErr := s.roles.List()
	if err != nil || rolesErr != nil {
		fail(w, 503, "暂时无法读取搜索来源")
		return
	}
	results := make([]libraryMatch, 0, 36)
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		sess, err := s.session(entry.ID)
		if err != nil {
			continue
		}
		messages := sess.Messages()
		for i := len(messages) - 1; i >= 0; i-- {
			message := messages[i]
			if message.Role != "user" && message.Role != "assistant" {
				continue
			}
			if excerpt := searchExcerpt(message.Content, query); excerpt != "" {
				anchor := message.ID
				if anchor == "" {
					anchor = strconv.Itoa(i)
				}
				results = append(results, libraryMatch{Kind: "session", ID: entry.ID, RoleID: sess.RoleID(),
					Title: title(messages), Excerpt: excerpt, Anchor: anchor})
				break
			}
		}
		if len(results) == 12 {
			break
		}
	}
	memories, documents := 0, 0
	for _, role := range roles {
		if ctx.Err() != nil {
			return
		}
		items, _ := s.memory.List(role.ID)
		for _, item := range items {
			if memories == 12 {
				break
			}
			if excerpt := searchExcerpt(item.Content, query); excerpt != "" {
				results = append(results, libraryMatch{Kind: "memory", ID: item.ID, RoleID: role.ID, Title: "长期记忆", Excerpt: excerpt})
				memories++
			}
		}
		docs, _ := s.courseware.List(role.ID)
		for _, doc := range docs {
			if ctx.Err() != nil {
				return
			}
			if documents == 12 {
				break
			}
			excerpt := ""
			offset := 0
			if !strings.Contains(strings.ToLower(doc.Name), query) {
				_, text, source, err := s.courseware.Read(role.ID, doc.ID, query, 0, 500)
				if err != nil {
					continue
				}
				offset, excerpt = source.Start, searchExcerpt(text, query)
			}
			results = append(results, libraryMatch{Kind: "courseware", ID: doc.ID, RoleID: role.ID,
				Title: doc.Name, Excerpt: excerpt, Offset: offset})
			documents++
		}
	}
	writeJSON(w, 200, results)
}
