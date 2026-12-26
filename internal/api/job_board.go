package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"time"

	"chat-agent/plugins/builtin/workspace"
)

// jobBoardItem is one row of the cross-session job board. It keeps the source
// session (and its current title) because the same id may exist in two sessions.
type jobBoardItem struct {
	Session      string    `json:"session"`
	SessionTitle string    `json:"session_title,omitempty"`
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Status       string    `json:"status"`
	Updated      time.Time `json:"updated"`
}

type jobBoardPage struct {
	Items       []jobBoardItem `json:"items"`
	Next        string         `json:"next,omitempty"`
	Unavailable int            `json:"unavailable,omitempty"`
}

func jobBoardActive(status string) bool {
	switch status {
	case "running", "queued", "pending", "cancel_requested":
		return true
	}
	return false
}

// jobBoardLess is the stable order shared by the list and its cursor: work in
// flight first, then the newest update; the remaining keys only break ties.
func jobBoardLess(a, b jobBoardItem) bool {
	activeA, activeB := jobBoardActive(a.Status), jobBoardActive(b.Status)
	if activeA != activeB {
		return activeA
	}
	if !a.Updated.Equal(b.Updated) {
		return a.Updated.After(b.Updated)
	}
	if a.Session != b.Session {
		return a.Session < b.Session
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.ID < b.ID
}

// jobBoard serves the whole board for the signed-in user: every session they
// may read is filtered on the server, then ordered and paged with an opaque
// cursor so a client never scans session pages one by one.
func (s *Server) jobBoard(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	q := r.URL.Query()
	limit := 20
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			fail(w, 400, "作业分页大小无效")
			return
		}
		limit = n
	}
	activeOnly := q.Get("active") == "1" || q.Get("active") == "true"
	var cursor jobBoardItem
	if raw := q.Get("cursor"); raw != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.Session == "" || cursor.ID == "" || cursor.Kind == "" {
			fail(w, 400, "作业游标无效")
			return
		}
	}
	entries, err := s.runtime.Entries()
	if err != nil {
		fail(w, 500, "无法读取作业列表")
		return
	}
	items := []jobBoardItem{}
	unavailable := 0
	for _, entry := range entries {
		if r.Context().Err() != nil {
			return
		}
		sess, err := s.session(entry.ID)
		if err != nil {
			continue
		}
		local := s.localJobsVisible(entry.ID)
		hasWorkspace := s.workspaceOperations != nil && s.hostToolAllowed(workspace.ID, "workspace_env", entry.ID, true)
		if !local && !hasWorkspace {
			continue
		}
		sessionTitle := title(sess.Messages())
		if hasWorkspace {
			ops, err := s.workspaceOperations.Operations(r.Context(), entry.ID)
			if err != nil {
				unavailable++
			} else {
				for _, op := range ops {
					if op.ID == "" {
						// Per-session placeholder for an unreadable executor.
						unavailable++
						continue
					}
					items = append(items, jobBoardItem{Session: entry.ID, SessionTitle: sessionTitle, ID: op.ID, Kind: op.Kind, Status: op.Status, Updated: op.Updated})
				}
			}
		}
		if local {
			for _, op := range s.localQueue.sessionJobs(entry.ID, sess.RoleID()) {
				items = append(items, jobBoardItem{Session: entry.ID, SessionTitle: sessionTitle, ID: op.ID, Kind: op.Kind, Status: op.Status, Updated: op.Updated})
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return jobBoardLess(items[i], items[j]) })
	if cursor.ID != "" {
		filtered := make([]jobBoardItem, 0, len(items))
		for _, item := range items {
			if jobBoardLess(cursor, item) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	if activeOnly {
		filtered := make([]jobBoardItem, 0, len(items))
		for _, item := range items {
			if jobBoardActive(item.Status) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	page := jobBoardPage{Items: items[:min(limit, len(items))], Unavailable: unavailable}
	if len(items) > limit {
		if raw, err := json.Marshal(items[limit-1]); err == nil {
			page.Next = base64.RawURLEncoding.EncodeToString(raw)
		}
	}
	writeJSON(w, 200, page)
}
