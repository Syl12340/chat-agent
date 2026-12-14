package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"chat-agent/internal/vmruntime"
	"chat-agent/plugins/builtin/workspace"
)

func (s *Server) sandboxPayload(r *http.Request, session, roleID string) (map[string]any, error) {
	payload := map[string]any{"executor_state": "not_offered", "shell_available": false}
	if s.workspaceOperations != nil && s.hostToolAllowed(workspace.ID, "workspace_env", session, true) {
		raw, err := s.workspaceOperations.ExecutionStatus(r.Context(), session)
		if err != nil {
			return nil, err
		}
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
			payload = parsed
		}
	}
	payload["workspace_jobs"] = s.workspaceOperations != nil && s.hostToolAllowed(workspace.ID, "workspace_env", session, true)
	if s.localJobsVisible(session) {
		devices, _ := s.localQueue.snapshot(s.config.LocalAgent.Devices)
		var online int
		for _, d := range devices {
			if d.Online {
				online++
			}
		}
		payload["local_agents"] = map[string]int{"configured": len(devices), "online": online}
	}
	if s.vmManager != nil {
		payload["vm_runtime"] = s.vmManager.Status(session, roleID)
	}
	return payload, nil
}

func (s *Server) workspaceSandboxStatus(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	payload, err := s.sandboxPayload(r, session, sess.RoleID())
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法读取沙箱状态")
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) resetWorkspaceSandbox(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	if !s.hostToolAllowed(workspace.ID, "workspace_shell", session, true) || (s.workspaceOperations == nil && s.vmManager == nil) {
		fail(w, http.StatusForbidden, "此会话未开放沙箱重置")
		return
	}
	s.mu.Lock()
	busy := s.runs[session] != nil
	s.mu.Unlock()
	if busy {
		fail(w, http.StatusConflict, "会话仍在执行，请等待任务结束后再重置")
		return
	}
	if s.workspaceOperations != nil {
		if err := s.workspaceOperations.ResetSessionShell(r.Context(), session); err != nil {
			if errors.Is(err, workspace.ErrShellBusy) {
				fail(w, http.StatusConflict, "Shell 仍在执行，请等待作业结束后再重置")
			} else {
				fail(w, http.StatusServiceUnavailable, "执行端未确认重置，请检查状态后重试")
			}
			return
		}
	}
	if s.vmManager != nil {
		if err := s.vmManager.DestroyIdle(r.Context(), session, sess.RoleID()); err != nil {
			if errors.Is(err, vmruntime.ErrBusy) {
				fail(w, http.StatusConflict, "实例仍在使用，已保留运行中的作业，请稍后重试")
			} else {
				fail(w, http.StatusServiceUnavailable, "沙箱实例清理失败，请重试")
			}
			return
		}
	}
	payload, err := s.sandboxPayload(r, session, sess.RoleID())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	payload["ok"] = true
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) workspaceOperationStatus(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	kind, operation := r.PathValue("kind"), r.PathValue("operation")
	if kind == "local_job_status" && r.Method == http.MethodGet {
		kind = "local_job"
	}
	q := r.URL.Query()
	paged := q.Has("stdout_offset") || q.Has("stderr_offset")
	var stdout, stderr int
	if paged {
		parse := func(name string) (int, bool) {
			if !q.Has(name) {
				return 0, true
			}
			n, err := strconv.Atoi(q.Get(name))
			return n, len(q[name]) == 1 && err == nil && n >= 0 && n <= 2<<20
		}
		var outOK, errOK bool
		stdout, outOK = parse("stdout_offset")
		stderr, errOK = parse("stderr_offset")
		if kind != "workspace_shell" || r.Method != http.MethodGet || !outOK || !errOK {
			fail(w, http.StatusBadRequest, "仅查询 Shell 作业时可指定有效的输出偏移量")
			return
		}
	}
	if kind == "local_job" && validID(operation) {
		session := r.PathValue("id")
		if !s.localJobsVisible(session) {
			fail(w, 404, "未开放本机作业")
			return
		}
		view, found := s.localQueue.scopedOperation(operation, session, sess.RoleID())
		if !found {
			fail(w, 404, "此会话没有该作业")
			return
		}
		if r.Method == http.MethodPost {
			if !s.localQueue.cancel(operation, "用户在会话中取消作业") {
				fail(w, 409, "作业已结束或正在等待核对")
				return
			}
			view, found = s.localQueue.scopedOperation(operation, session, sess.RoleID())
			if !found {
				fail(w, 409, "回执已过期")
				return
			}
		}
		writeJSON(w, http.StatusOK, view)
		return
	}
	if !validID(operation) || (kind != "workspace_shell" && kind != "web_script") {
		fail(w, http.StatusBadRequest, "作业编号或类型无效")
		return
	}
	if s.workspaceOperations == nil || s.plugins == nil {
		fail(w, http.StatusNotFound, "当前执行端未提供此作业记录")
		return
	}
	if _, ok := s.plugins.Tool(kind); !ok {
		fail(w, http.StatusNotFound, "当前执行端未提供此作业记录")
		return
	}
	session := r.PathValue("id")
	if !s.hostToolAllowed(workspace.ID, kind, session, true) {
		fail(w, http.StatusForbidden, "这个会话没有工作区权限")
		return
	}
	var result json.RawMessage
	var err error
	switch {
	case r.Method == http.MethodPost:
		result, err = s.workspaceOperations.CancelOperation(r.Context(), session, kind, operation)
	case paged:
		result, err = s.workspaceOperations.ShellOutputPage(r.Context(), session, operation, stdout, stderr)
	default:
		result, err = s.workspaceOperations.OperationStatus(r.Context(), session, kind, operation)
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法核对原作业状态")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) localJobsVisible(session string) bool {
	return s.localQueue != nil && len(s.config.LocalAgent.Devices) > 0 && !s.publicChannelSession(session)
}

func (q *localQueue) sessionJobs(session, role string) []workspace.OperationSummary {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pruneExpiredLocked(time.Now())
	var items []workspace.OperationSummary
	for id, op := range q.operations {
		task, ok := q.tasks[id]
		if !ok || task.SessionID != session || task.RoleID != role {
			continue
		}
		updated := op.CreatedAt
		if op.ClaimedAt != nil {
			updated = *op.ClaimedAt
		}
		if op.CompletedAt != nil {
			updated = *op.CompletedAt
		}
		items = append(items, workspace.OperationSummary{ID: id, Kind: "local_job", Status: op.Status, Updated: updated})
	}
	return items
}

func (s *Server) workspaceOperationsList(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.get(w, r)
	if !ok {
		return
	}
	session := r.PathValue("id")
	local := s.localJobsVisible(session)
	items := []workspace.OperationSummary{}
	if s.workspaceOperations != nil && s.hostToolAllowed(workspace.ID, "workspace_env", session, true) {
		jobs, err := s.workspaceOperations.Operations(r.Context(), session)
		if err != nil {
			if !local {
				fail(w, 503, "暂时无法读取作业列表")
				return
			}
			items = append(items, workspace.OperationSummary{Kind: "workspace_shell", Status: "unavailable"})
		} else {
			items = append(items, jobs...)
		}
	} else if !local {
		fail(w, 404, "这个会话没有工作区")
		return
	}
	if local {
		items = append(items, s.localQueue.sessionJobs(session, sess.RoleID())...)
	}
	active := func(status string) bool {
		return status == "running" || status == "queued" || status == "cancel_requested"
	}
	sort.SliceStable(items, func(i, j int) bool {
		if (items[i].ID == "") != (items[j].ID == "") {
			return items[i].ID == ""
		}
		if active(items[i].Status) != active(items[j].Status) {
			return active(items[i].Status)
		}
		return items[i].Updated.After(items[j].Updated)
	})
	writeJSON(w, 200, items[:min(50, len(items))])
}
