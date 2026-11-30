package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"chat-agent/internal/turns"
)

const recoveryRequestPrefix = "recover-checkpoint-"
const recoveryMessage = "从这个会话最后一个已保存步骤继续。先根据已保存的工具结果核对进度。尚无回执的外部操作结果未知，不要重放或补做，说明哪些事项需要我确认。"

type turnCheckpoint struct {
	RequestID  string `json:"request_id"`
	Step       int    `json:"step"`
	HistoryEnd int    `json:"history_end"`
	Plan       string `json:"plan,omitempty"`
}

func (s *Server) readTurnCheckpoint(id string) (turnCheckpoint, error) {
	data, err := os.ReadFile(filepath.Join(s.runtime.Root(), id, "turn-checkpoint.json"))
	if err != nil {
		return turnCheckpoint{}, err
	}
	var checkpoint turnCheckpoint
	if len(data) > 64<<10 || json.Unmarshal(data, &checkpoint) != nil || len(checkpoint.Plan) > 8<<10 {
		return turnCheckpoint{}, fmt.Errorf("invalid turn checkpoint")
	}
	return checkpoint, nil
}

func recoveryID(previous string) string {
	return fmt.Sprintf("%s%x", recoveryRequestPrefix, sha256.Sum256([]byte(previous)))
}

func (s *Server) recoverableCheckpoint(id string, items []turns.Turn, historySize int) *turnCheckpoint {
	if len(items) == 0 {
		return nil
	}
	last := items[len(items)-1]
	if last.Origin.Kind != "" || (last.Status != "interrupted" && last.Status != "failed") {
		return nil
	}
	point, err := s.readTurnCheckpoint(id)
	if err != nil || point.RequestID != last.ID || point.Step < 1 || point.HistoryEnd <= last.StartIndex || point.HistoryEnd > historySize {
		return nil
	}
	return &point
}

func (s *Server) recoverTurn(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	id, previous := r.PathValue("id"), r.PathValue("request")
	rid := recoveryID(previous)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		fail(w, 503, "服务正在关闭")
		return
	}
	items, paused, err := s.turns.List(id)
	if err != nil {
		turnFailure(w, err)
		return
	}
	for _, item := range items {
		if item.ID == rid {
			writeJSON(w, 200, item)
			return
		}
	}
	point := s.recoverableCheckpoint(id, items, len(sess.Messages()))
	if !paused || s.runs[id] != nil || point == nil || point.RequestID != previous || s.publicChannelSession(id) {
		fail(w, 409, "没有可恢复的当前步骤，请刷新会话")
		return
	}
	if len(s.runs) >= 4 {
		fail(w, 429, "同时生成的会话过多")
		return
	}
	original := items[len(items)-1]
	if _, err := s.selectChat(original.Model, original.Thinking); err != nil {
		fail(w, 409, "原模型已不可用，请选择模型后发送新消息")
		return
	}
	turn, _, err := s.turns.ResumeCheckpoint(id, rid, previous, recoveryMessage, original.Model, original.Thinking)
	if err != nil {
		turnFailure(w, err)
		return
	}
	s.startTurnWorkerLocked(id, sess)
	writeJSON(w, 202, turn)
}
