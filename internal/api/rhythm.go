package api

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"chat-agent/internal/companion"
)

// rhythmRequest replaces the whole override set for one conversation. A null
// (or absent) field returns to inherited defaults.
type rhythmRequest struct {
	Revision   int    `json:"revision"`
	Proactive  *bool  `json:"proactive"`
	QuietStart string `json:"quiet_start"`
	QuietEnd   string `json:"quiet_end"`
	MaxBubbles *int   `json:"max_bubbles"`
	Stickers   *bool  `json:"stickers"`
	Voice      *bool  `json:"voice"`
}

type rhythmView struct {
	SessionID  string     `json:"session_id"`
	Revision   int        `json:"revision"`
	Proactive  *bool      `json:"proactive"`
	QuietStart string     `json:"quiet_start"`
	QuietEnd   string     `json:"quiet_end"`
	MaxBubbles *int       `json:"max_bubbles"`
	Stickers   *bool      `json:"stickers"`
	Voice      *bool      `json:"voice"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
	// Unanswered is the role-wide streak of check-ins nobody replied to.
	Unanswered int `json:"unanswered_count"`
}

func viewRhythm(record companion.SessionRhythm) rhythmView {
	return rhythmView{
		SessionID: record.SessionID, Revision: record.Revision,
		Proactive: record.Proactive, QuietStart: record.QuietStart, QuietEnd: record.QuietEnd,
		MaxBubbles: record.MaxBubbles, Stickers: record.Stickers, Voice: record.Voice,
		UpdatedAt: record.UpdatedAt,
	}
}

func (s *Server) getSessionRhythm(w http.ResponseWriter, r *http.Request) {
	sessionID, roleID, ok := s.surfaceSession(w, r)
	if !ok {
		return
	}
	record, exists := s.rhythm.Get(sessionID)
	if !exists {
		record = companion.NewSessionRhythm(sessionID)
	}
	view := viewRhythm(record)
	if items, err := s.life.Care(roleID); err == nil {
		sort.SliceStable(items, func(i, j int) bool {
			a, b := items[i].CreatedAt, items[j].CreatedAt
			if items[i].AttemptedAt != nil {
				a = *items[i].AttemptedAt
			}
			if items[j].AttemptedAt != nil {
				b = *items[j].AttemptedAt
			}
			return a.After(b)
		})
		view.Unanswered = s.careUnansweredStreak(roleID, items, time.Now())
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) putSessionRhythm(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := s.surfaceSession(w, r)
	if !ok {
		return
	}
	var input rhythmRequest
	if !decodeInput(w, r, &input) {
		return
	}
	next := companion.SessionRhythm{
		Proactive: input.Proactive, QuietStart: input.QuietStart, QuietEnd: input.QuietEnd,
		MaxBubbles: input.MaxBubbles, Stickers: input.Stickers, Voice: input.Voice,
	}
	saved, err := s.rhythm.Set(sessionID, input.Revision, next)
	if err != nil {
		writeRhythmFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewRhythm(saved))
}

func (s *Server) deleteSessionRhythm(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := s.surfaceSession(w, r)
	if !ok {
		return
	}
	revision, err := strconv.Atoi(r.URL.Query().Get("revision"))
	if err != nil || revision < 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "缺少有效的 revision"})
		return
	}
	if err = s.rhythm.Reset(sessionID, revision); err != nil {
		writeRhythmFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reset": true, "session_id": sessionID})
}

func writeRhythmFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, companion.ErrRhythmConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "节律设置已被更新，请刷新后重试。"})
	case errors.Is(err, companion.ErrRhythmInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "节律设置不合法：最大气泡为 1–3，静默时段需成对且起止不同。"})
	default:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "节律设置暂时不可用，请稍后重试。"})
	}
}

// rhythmBlocksProactive reports whether this conversation's override mutes
// proactive messages right now: switched off, or inside its own quiet window.
func (s *Server) rhythmBlocksProactive(sessionID string, now time.Time) bool {
	if s.rhythm == nil {
		return false
	}
	override, ok := s.rhythm.Get(sessionID)
	if !ok {
		return false
	}
	if override.Proactive != nil && !*override.Proactive {
		return true
	}
	return override.QuietStart != "" &&
		companion.QuietWindowContains(override.QuietStart, override.QuietEnd, now, s.location)
}

// clampReplyBubbles applies a per-session bubble ceiling without losing words:
// anything past the ceiling is folded into the last bubble.
func (s *Server) clampReplyBubbles(sessionID string, parts []string) []string {
	if len(parts) < 2 || s.rhythm == nil {
		return parts
	}
	override, ok := s.rhythm.Get(sessionID)
	if !ok || override.MaxBubbles == nil {
		return parts
	}
	limit := *override.MaxBubbles
	if limit >= len(parts) {
		return parts
	}
	if limit < 1 {
		limit = 1
	}
	merged := append([]string(nil), parts[:limit-1]...)
	merged = append(merged, strings.Join(parts[limit-1:], "\n\n"))
	return merged
}
