package api

import "net/http"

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
	result, err := s.workspaceOperations.OperationStatus(r.Context(), r.PathValue("id"), kind, operation)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "暂时无法核对原作业状态")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
