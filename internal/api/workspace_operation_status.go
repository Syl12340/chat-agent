package api

import (
	"encoding/json"
	"net/http"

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
	if s.vmManager != nil {
		if err := s.vmManager.Destroy(r.Context(), session, sess.RoleID()); err != nil {
			fail(w, http.StatusServiceUnavailable, "沙箱实例清理失败，请重试")
			return
		}
	}
	if s.workspaceOperations != nil {
		if err := s.workspaceOperations.ResetSessionShell(session); err != nil {
			fail(w, http.StatusServiceUnavailable, "重置工作区 Shell 状态失败，请重试")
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
	if _, ok := s.get(w, r); !ok {
		return
	}
	kind, operation := r.PathValue("kind"), r.PathValue("operation")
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
	control := s.workspaceOperations.OperationStatus
	if r.Method == http.MethodPost {
		control = s.workspaceOperations.CancelOperation
	}
	result, err := control(r.Context(), session, kind, operation)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法核对原作业状态")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) workspaceOperationsList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	session := r.PathValue("id")
	if s.workspaceOperations == nil || !s.hostToolAllowed(workspace.ID, "workspace_env", session, true) {
		fail(w, http.StatusNotFound, "这个会话没有工作区")
		return
	}
	items, err := s.workspaceOperations.Operations(r.Context(), session)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法读取作业列表")
		return
	}
	writeJSON(w, http.StatusOK, items)
}
