package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"chat-agent/internal/presentation"
)

func newSurfaceRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("surface-%d", time.Now().UnixNano())
	}
	return "surface-" + hex.EncodeToString(b[:])
}

// surfaceItem returns a snapshot of one persistent surface scoped to the
// session and role that the caller was authenticated for.
func (s *Server) surfaceItem(sessionID, roleID, surfaceID string) (persistentSurface, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, doc, err := s.surfaceStore().byID(sessionID, roleID, surfaceID)
	if err != nil {
		return persistentSurface{}, err
	}
	for _, item := range doc.Items {
		if item.ID == surfaceID {
			return item, nil
		}
	}
	return persistentSurface{}, errSurfaceMissing
}

// surfaceAction accepts a declarative card interaction. The version check
// happens before any side effect and a conflict returns the current snapshot
// so the caller can redraw instead of acting on a stale card.
func (s *Server) surfaceAction(w http.ResponseWriter, r *http.Request) {
	sessionID, roleID, ok := s.surfaceSession(w, r)
	if !ok {
		return
	}
	surfaceID := r.PathValue("surface")
	if !validID(surfaceID) {
		surfaceFailure(w, errSurfaceInvalid)
		return
	}
	var input struct {
		SurfaceID   string          `json:"surface_id"`
		Revision    int             `json:"revision"`
		Action      string          `json:"action"`
		Payload     json.RawMessage `json:"payload"`
		TriggerTurn bool            `json:"trigger_turn"`
	}
	if !decodeInput(w, r, &input) {
		return
	}
	if input.SurfaceID == "" {
		input.SurfaceID = surfaceID
	}
	if input.SurfaceID != surfaceID {
		fail(w, http.StatusBadRequest, "卡片标识不匹配")
		return
	}
	action := presentation.SurfaceAction{SurfaceID: input.SurfaceID, Revision: input.Revision,
		Action: input.Action, Payload: input.Payload, TriggerTurn: input.TriggerTurn}
	if err := action.Validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.surfaceItem(sessionID, roleID, surfaceID)
	if err != nil {
		surfaceFailure(w, err)
		return
	}
	if item.Revision != action.Revision {
		latest := item
		s.resolveSurfaceView(sessionID, roleID, &latest.View)
		writeJSON(w, http.StatusConflict, map[string]any{"error": "卡片已经更新，请按最新版本重试", "latest": latest})
		return
	}
	result := map[string]any{"accepted": true, "surface_id": surfaceID, "revision": item.Revision, "action": action.Action}
	if action.TriggerTurn {
		requestID := newSurfaceRequestID()
		// A surface interaction is ordinary web-user input: no channel origin
		// (validOrigin only accepts channel bindings) and no approval shortcut.
		turn, duplicate, err := s.SubmitTurn(r.Context(), TurnSubmission{SessionID: sessionID, RequestID: requestID,
			Content: action.TurnText(), Mode: "auto"})
		if err != nil {
			turnSubmissionFailure(w, err)
			return
		}
		result["triggered"] = true
		result["turn_id"] = turn.ID
		result["duplicate"] = duplicate
	} else {
		result["triggered"] = false
	}
	writeJSON(w, http.StatusAccepted, result)
}

// surfaceBindings is the only source for {{path}} placeholders. Model-written
// cards never read files or environment; they can only name this small set of
// host-owned facts, and the value is taken from the host at render time.
func (s *Server) surfaceBindings(sessionID, roleID string) func(string) (string, bool) {
	return func(path string) (string, bool) {
		if path == "host.summary" {
			return s.hostSummary(), true
		}
		if strings.HasPrefix(path, "job.") {
			rest := strings.TrimPrefix(path, "job.")
			if i := strings.LastIndex(rest, "."); i > 0 {
				if value, ok := s.surfaceJobField(sessionID, roleID, rest[:i], rest[i+1:]); ok {
					return value, true
				}
			}
		}
		return "", false
	}
}

func (s *Server) hostSummary() string {
	s.mu.Lock()
	running := len(s.runs)
	s.mu.Unlock()
	sessions := 0
	if s.runtime != nil {
		if entries, err := s.runtime.Entries(); err == nil {
			sessions = len(entries)
		}
	}
	return fmt.Sprintf("%d 个会话 · %d 个进行中", sessions, running)
}

// surfaceJobField answers the small read-only job binding vocabulary:
// {{job.<id>.status}} and {{job.<id>.kind}}.
func (s *Server) surfaceJobField(sessionID, roleID, id, field string) (string, bool) {
	if field != "status" && field != "kind" {
		return "", false
	}
	if s.localJobsVisible(sessionID) {
		for _, op := range s.localQueue.sessionJobs(sessionID, roleID) {
			if op.ID != id {
				continue
			}
			if field == "status" {
				return op.Status, true
			}
			return op.Kind, true
		}
	}
	s.mediaMu.Lock()
	record, err := s.readImageJob(sessionID, id)
	s.mediaMu.Unlock()
	if err != nil {
		return "", false
	}
	if field == "status" {
		return record.Status, true
	}
	return "image_generate", true
}

func (s *Server) resolveSurfaceView(sessionID, roleID string, view *presentation.View) {
	if view == nil {
		return
	}
	presentation.ResolveBindings(view, s.surfaceBindings(sessionID, roleID))
}

// markSurfaceRepair records that the presentation tool already returned a
// field-level error for this turn. The first failure is repaired silently; a
// second failure in the same turn degrades to the plain-text fallback.
func (s *Server) markSurfaceRepair(requestID string) (already bool) {
	s.surfaceRepairMu.Lock()
	defer s.surfaceRepairMu.Unlock()
	if s.surfaceRepaired == nil {
		s.surfaceRepaired = map[string]bool{}
	}
	if s.surfaceRepaired[requestID] {
		return true
	}
	// FIFO eviction: forget the oldest entries one at a time. Clearing the
	// whole table would also forget repairs that still belong to the turn that
	// is running right now.
	for len(s.surfaceRepaired) >= 512 && len(s.surfaceRepairedOrder) > 0 {
		oldest := s.surfaceRepairedOrder[0]
		s.surfaceRepairedOrder = s.surfaceRepairedOrder[1:]
		delete(s.surfaceRepaired, oldest)
	}
	s.surfaceRepaired[requestID] = true
	s.surfaceRepairedOrder = append(s.surfaceRepairedOrder, requestID)
	return false
}
