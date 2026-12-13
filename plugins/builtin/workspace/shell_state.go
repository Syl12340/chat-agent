package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"chat-agent/internal/storage"
)

func (p *Plugin) saveShellLog(id string, out shellResult) string {
	const dir = "shell-logs"
	if err := p.root.MkdirAll(dir, 0700); err != nil {
		return ""
	}
	path := dir + "/" + id + ".log"
	file, err := p.root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ""
	}
	write := func(label, captured, tail string, total int) error {
		if _, err := fmt.Fprintf(file, "%s (%d bytes)\n%s\n", label, total, captured); err != nil {
			return err
		}
		if total > shellCapture {
			_, err := fmt.Fprintf(file, "[capture capped; final bytes follow]\n%s\n", tail)
			return err
		}
		return nil
	}
	err = errors.Join(write("stdout", out.Stdout, out.StdoutTail, out.StdoutBytes),
		write("stderr", out.Stderr, out.StderrTail, out.StderrBytes), file.Close())
	if err != nil {
		_ = p.root.Remove(path)
		return ""
	}
	return path
}

func (p *Plugin) shellCwd(session string) string {
	if p.root != nil && storage.ValidID(session) {
		path := filepath.Join(p.jobs.dir, "cwd", session)
		if value, err := os.ReadFile(path); err == nil && allowedPath(string(value)) {
			if info, err := p.root.Stat(string(value)); err == nil && info.IsDir() {
				return string(value)
			}
		}
	}
	return "."
}

func (p *Plugin) saveShellCwd(session, cwd string) error {
	dir := filepath.Join(p.jobs.dir, "cwd")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return storage.Replace(filepath.Join(dir, session), []byte(cwd))
}

var ErrShellBusy = errors.New("shell is starting, running or resetting in this session")

// Serialize reset with directory resolution and the running-job handoff. Do
// not hold the jobs mutex during worker I/O or block unrelated status reads.
func (j *shellJobs) beginChange(session string, reset bool) (func(), error) {
	if !storage.ValidID(session) {
		return nil, os.ErrInvalid
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.changing[session] {
		return nil, ErrShellBusy
	}
	for _, job := range j.active {
		if reset && job.session == session {
			return nil, ErrShellBusy
		}
	}
	if j.changing == nil {
		j.changing = make(map[string]bool)
	}
	j.changing[session] = true
	return func() {
		j.mu.Lock()
		delete(j.changing, session)
		j.mu.Unlock()
	}, nil
}

// ResetSessionShell also clears the independent worker's saved directory.
// Workspaces, persistent homes, and receipts are intentionally retained.
func (p *Plugin) ResetSessionShell(ctx context.Context, session string) error {
	release, err := p.jobs.beginChange(session, true)
	if err != nil {
		return err
	}
	defer release()
	if p.worker != nil {
		var ack struct {
			Reset bool `json:"reset"`
		}
		err := p.worker.call(ctx, "/v1/operations/reset", map[string]string{"session": session}, &ack)
		var rejected *workerRejection
		if errors.As(err, &rejected) && rejected.code == http.StatusConflict {
			return ErrShellBusy
		}
		if err != nil || !ack.Reset {
			return errors.New("worker directory reset not confirmed")
		}
	}
	if p.jobs.dir == "" {
		return nil
	}
	err = os.Remove(filepath.Join(p.jobs.dir, "cwd", session))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func validShellDomains(domains []string) bool {
	if len(domains) > 8 {
		return false
	}
	for _, domain := range domains {
		if len(domain) > 253 || !strings.Contains(domain, ".") || net.ParseIP(domain) != nil {
			return false
		}
		for _, label := range strings.Split(domain, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return false
			}
			for _, c := range label {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return false
				}
			}
		}
	}
	return true
}

type shellPolicyDenial struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

// Stderr is a diagnostic hint. It cannot authorize or retry an operation.
func classifyShellDenial(stderr string, suggestDownload bool) *shellPolicyDenial {
	message := strings.ToLower(stderr)
	switch {
	case suggestDownload && strings.Contains(message, "operation not permitted") && strings.Contains(message, "socket"):
		return &shellPolicyDenial{"SANDBOX_POLICY_DENIED", "network_blocked", "Socket access may have been blocked. For files, request approved HTTPS domains and use ca-web get."}
	case strings.Contains(message, "permission denied") || strings.Contains(message, "read-only file system"):
		return &shellPolicyDenial{"SANDBOX_POLICY_DENIED", "path_blocked", "Check the workspace path and requested write scope. Host paths outside that scope cannot be approved."}
	default:
		return nil
	}
}
