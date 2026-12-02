package api

import (
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"time"

	"chat-agent/plugins/builtin/workspace"
)

func (s *Server) workspaceFile(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.get(w, r); !ok {
		return
	}
	session := r.PathValue("id")
	if !s.hostToolAllowed(workspace.ID, "workspace_share", session, true) || s.config.HostTools.WorkspaceRoot == "" || !s.pluginPolicy.PluginEnabled(workspace.ID) || !s.pluginPolicy.Grant(workspace.ID, workspace.Permission) {
		fail(w, http.StatusForbidden, "这个会话没有服务器工作区权限")
		return
	}
	digest := r.PathValue("sha")
	path := r.URL.Query().Get("path")
	name := filepath.Base(path)
	var body io.ReadSeeker
	if r.URL.Query().Get("snapshot") == "1" {
		if s.workspaceOperations == nil {
			fail(w, http.StatusNotFound, "文件不存在")
			return
		}
		file, err := s.workspaceOperations.OpenArtifact(session, digest)
		if err != nil {
			fail(w, http.StatusNotFound, "文件不存在")
			return
		}
		defer file.Close()
		body = file
	} else {
		select {
		case legacyWorkspaceDownloads <- struct{}{}:
			defer func() { <-legacyWorkspaceDownloads }()
		default:
			fail(w, http.StatusTooManyRequests, "文件正在校验，请稍后重试")
			return
		}
		reader, _, err := workspace.SnapshotDownload(s.config.HostTools.WorkspaceRoot, path, digest)
		if err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		body = reader
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Content-Type", workspace.DownloadMediaType(path))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"sha256-`+digest+`"`)
	http.ServeContent(w, r, name, time.Time{}, body)
}

var legacyWorkspaceDownloads = make(chan struct{}, 1)
