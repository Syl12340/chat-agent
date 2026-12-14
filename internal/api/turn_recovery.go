package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"chat-agent/internal/probe"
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

type turnRunState struct {
	RequestID string `json:"request_id"`
	probe.Checkpoint
}

// A receipt from a previously dispatched operation can wake a turn that was
// interrupted by a Core restart. Recovery only sees the existing receipt.
// A canceled turn, changed scope or a newer user turn is never woken this way.
func (s *Server) resumeReconciledRemote(operation string) {
	if s.turns == nil || s.runtime == nil || !validID(operation) {
		return
	}
	s.localQueue.mu.Lock()
	task, present := s.localQueue.tasks[operation]
	view := s.localQueue.operations[operation]
	s.localQueue.mu.Unlock()
	if !present || view.Status != "completed" || !validID(task.SessionID) || !validID(task.RequestID) ||
		view.RequestSHA != localTaskDigest(task) || view.ClaimedAt == nil {
		return
	}
	raw, err := os.ReadFile(filepath.Join(s.runtime.Root(), task.SessionID, "turn-state.json"))
	var state turnRunState
	if err != nil || len(raw) > 8192 || json.Unmarshal(raw, &state) != nil ||
		state.State != probe.CheckpointRemote || state.RequestID != task.RequestID || state.PendingOperationID != operation {
		return
	}
	sess, err := s.session(task.SessionID)
	if err != nil || sess.RoleID() != task.RoleID {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.runs[task.SessionID] != nil || s.publicChannelSession(task.SessionID) {
		return
	}
	// The batch root is not necessarily the last message: a long turn collects
	// supplements after it, and the transcript window can start past it.
	items, paused, err := s.turns.LatestBatch(task.SessionID)
	if err != nil || !paused || len(items) == 0 {
		return
	}
	root, ok := turns.RecoveryRoot(items)
	if !ok || root.ID != task.RequestID || root.Status != "interrupted" ||
		state.HistoryIndex <= root.StartIndex || state.HistoryIndex > len(sess.Messages()) {
		return
	}
	if _, err := s.selectChat(root.Model, root.Thinking); err != nil {
		return
	}
	if !s.canStartLocked() {
		if s.remoteRecoveries == nil {
			s.remoteRecoveries = make(map[string]struct{})
		}
		s.remoteRecoveries[operation] = struct{}{}
		return
	}
	message := "远端已补交原操作回执。先用 local_job_status 查询原编号 " + operation + "，根据已有结果继续。禁止重放该操作。"
	if _, duplicate, err := s.turns.ResumeCheckpoint(task.SessionID, recoveryID(root.ID), root.ID, message, root.Model, root.Thinking); err != nil || duplicate {
		return
	}
	s.startTurnWorkerLocked(task.SessionID, sess)
}

// The completed operation and waiting checkpoint are already on disk when
// the device receives its ACK. Reconstruct any deferred work after restart.
func (s *Server) restoreRemoteRecoveries() {
	s.localQueue.mu.Lock()
	var completed []string
	for id, operation := range s.localQueue.operations {
		if operation.Status == "completed" && operation.ClaimedAt != nil {
			completed = append(completed, id)
		}
	}
	s.localQueue.mu.Unlock()
	for _, id := range completed {
		s.resumeReconciledRemote(id)
	}
}

func (s *Server) retryRemoteRecoveries() {
	s.mu.Lock()
	if s.closing || !s.canStartLocked() || len(s.remoteRecoveries) == 0 {
		s.mu.Unlock()
		return
	}
	pending := s.remoteRecoveries
	s.remoteRecoveries = nil
	s.mu.Unlock()
	for operation := range pending {
		s.resumeReconciledRemote(operation)
	}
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

// recoverableCheckpoint reports the saved step of the newest batch, together with
// the batch root it belongs to.
//
// The batch is read on its own rather than taken from the transcript window: a long
// turn collects supplements after its root, and once it has collected enough the
// window starts past the root, so the batch would look unrecoverable.
func (s *Server) recoverableCheckpoint(id string, historySize int) (*turnCheckpoint, turns.Turn) {
	items, _, err := s.turns.LatestBatch(id)
	if err != nil || len(items) == 0 {
		return nil, turns.Turn{}
	}
	root, ok := turns.RecoveryRoot(items)
	if !ok {
		return nil, turns.Turn{}
	}
	point, err := s.readTurnCheckpoint(id)
	if err != nil || point.RequestID != root.ID || point.Step < 1 || point.HistoryEnd <= root.StartIndex || point.HistoryEnd > historySize {
		return nil, turns.Turn{}
	}
	return &point, root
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
	point, original := s.recoverableCheckpoint(id, len(sess.Messages()))
	if !paused || s.runs[id] != nil || point == nil || point.RequestID != previous || s.publicChannelSession(id) {
		fail(w, 409, "没有可恢复的当前步骤，请刷新会话")
		return
	}
	if !s.canStartLocked() {
		fail(w, 429, "同时生成的会话过多")
		return
	}
	if _, err := s.selectChat(original.Model, original.Thinking); err != nil {
		fail(w, 409, "原模型已不可用，请选择模型后发送新消息")
		return
	}
	message := recoveryMessage
	var state turnRunState
	if data, e := os.ReadFile(filepath.Join(s.runtime.Root(), id, "turn-state.json")); e == nil && len(data) <= 16<<10 && json.Unmarshal(data, &state) == nil && state.RequestID == previous && state.State == probe.CheckpointWaiting {
		message += receiptRecoveryHint(state.Checkpoint)
	}
	turn, _, err := s.turns.ResumeCheckpoint(id, rid, previous, message, original.Model, original.Thinking)
	if err != nil {
		turnFailure(w, err)
		return
	}
	s.startTurnWorkerLocked(id, sess)
	writeJSON(w, 202, turn)
}

// Recovery is read-only advice. Never reconstruct a dispatch or approval from disk.
func receiptRecoveryHint(point probe.Checkpoint) string {
	jobs := point.PendingOperations
	if len(jobs) == 0 {
		jobs = []probe.ReceiptCursor{{Tool: point.WaitingTool, OperationID: point.PendingOperationID, StdoutOffset: point.StdoutOffset, StderrOffset: point.StderrOffset}}
	}
	if len(jobs) > probe.MaxReceiptGroup {
		return ""
	}
	hint := ""
	for _, job := range jobs {
		if !validID(job.OperationID) || min(job.StdoutOffset, job.StderrOffset) < 0 || max(job.StdoutOffset, job.StderrOffset) > 2<<20 {
			continue
		}
		switch job.Tool {
		case "workspace_shell", "workspace_env", "web_script", "local_job_status":
			hint += fmt.Sprintf(" 中断时在等待 %s 原作业 %s。只查询该编号的状态，标准输出和错误输出偏移分别为 %d、%d。", job.Tool, job.OperationID, job.StdoutOffset, job.StderrOffset)
		}
	}
	return hint
}
