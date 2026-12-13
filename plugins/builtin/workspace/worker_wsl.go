package workspace

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// WSL is a transport to the same Linux worker. Its distribution and exact
// shared directory are operator choices, never fields in a tool request.
const wslWorkspace = "/srv/chat-agent/workspace"

var distroName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")

func wslWorkspaceMatches(root, distro string) bool {
	if !distroName.MatchString(distro) {
		return false
	}
	path := strings.ReplaceAll(root, "\\", "/")
	if !strings.HasPrefix(path, "//") {
		return false
	}
	path = strings.TrimPrefix(path, "//?/UNC/")
	for _, host := range []string{"wsl.localhost", "wsl$"} {
		if strings.EqualFold(strings.TrimPrefix(path, "//"), host+"/"+distro+wslWorkspace) && strings.HasSuffix(path, wslWorkspace) {
			return true
		}
	}
	return false
}

// A missing executor leaves the desktop's scoped file operations available.
func (p *Plugin) configureWSL(distro string) error {
	if runtime.GOOS != "windows" || !p.desktopLocal || !wslWorkspaceMatches(p.path, distro) {
		return errors.New("WSL requires the matching desktop distribution and /srv/chat-agent/workspace")
	}
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "wsl.exe")
	if !filepath.IsAbs(exe) {
		return errors.New("WSL executable unavailable")
	}
	worker := &shellWorker{scope: fmt.Sprintf("%x", sha256.Sum256([]byte(wslWorkspace))), client: &http.Client{
		Transport:     wslRoundTrip{exe, distro},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var info workerInfo
	if err := worker.call(ctx, "/v1/info", nil, &info); err != nil || info.Backend != "bubblewrap" || !info.PersistentHome || !info.Loopback || info.TaskMemoryBytes == 0 || info.TaskPIDs == 0 {
		p.wslOffline = true
		return nil
	}
	p.worker = worker
	return nil
}

type wslRoundTrip struct{ exe, distro string }

// Read a single HTTP request on stdin, forward to the service user's private
// socket and exit. There is no shell interpolation, TCP listener or fallback
// to PowerShell. Limit the response even if a worker misbehaves.
const wslRelay = `import os,socket,sys
if os.geteuid()==0: sys.exit(2)
data=sys.stdin.buffer.read(270337)
if len(data)>270336: sys.exit(2)
with socket.socket(socket.AF_UNIX) as sock:
 sock.settimeout(12)
 sock.connect("/run/chat-agent-shell/control.sock")
 sock.sendall(data)
 budget=278528
 while budget:
  data=sock.recv(min(65536,budget))
  if not data: break
  sys.stdout.buffer.write(data)
  budget-=len(data)
 if not budget: sys.exit(3)`

func (t wslRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.Close = true
	var wire bytes.Buffer
	if err := req.Write(&wire); err != nil || wire.Len() > 264<<10 {
		return nil, errors.New("invalid worker request")
	}
	cmd := exec.CommandContext(req.Context(), t.exe, "--distribution", t.distro, "--user", "chat-agent", "--exec", "/usr/bin/python3", "-I", "-S", "-c", wslRelay)
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "WINDIR=" + os.Getenv("SystemRoot")}
	cmd.Stdin = &wire
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err != nil {
		return nil, errors.New("WSL worker transport interrupted")
	}
	response, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(output)), req)
	if err != nil {
		return nil, io.ErrUnexpectedEOF
	}
	return response, nil
}
