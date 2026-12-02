package api

import (
	"net/http"

	"chat-agent/plugins/builtin/workspace"
)

func (s *Server) workspaceSandboxStatus(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if _, ok := s.get(w, r); !ok {
		return
	}
	if s.workspaceOperations == nil || !s.hostToolAllowed(workspace.ID, "workspace_env", session, true) {
		writeJSON(w, http.StatusOK, map[string]any{"executor_state": "not_offered", "shell_available": false})
		return
	}
	result, err := s.workspaceOperations.ExecutionStatus(r.Context(), session)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法读取沙箱状态")
		return
	}
	writeJSON(w, http.StatusOK, result)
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
