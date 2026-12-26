//go:build linux

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/storage"
)

// The control socket is private to Core and the worker's service identity.
// Neither its directory nor worker records are mounted into a command.
func RunShellWorker() error {
	if os.Geteuid() == 0 || !shellJobsConfigured() {
		return errors.New("shell worker needs a non-root account and delegated task cgroup")
	}
	state, socket := os.Getenv("CHAT_SHELL_WORKER_STATE"), os.Getenv("CHAT_SHELL_WORKER_LISTEN")
	if !filepath.IsAbs(state) || !filepath.IsAbs(socket) {
		return errors.New("shell worker needs absolute state and socket paths")
	}
	releaseSocket, err := claimWorkerSocket(socket)
	if err != nil {
		return err
	}
	defer releaseSocket()
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	p, err := New(os.Getenv("CHAT_WORKSPACE_ROOT"), state, "")
	if err != nil {
		return err
	}
	if err := p.ConfigureFileMode(os.Getenv("CHAT_WORKSPACE_MODE")); err != nil {
		return err
	}
	p.root, err = os.OpenRoot(p.path)
	if err != nil {
		return err
	}
	defer p.Stop(context.Background())
	p.workerService = true
	var disk shellDiskStatus
	if scratch := os.Getenv("CHAT_SHELL_SCRATCH"); scratch != "" {
		disk, err = verifyShellVolume(state, p.path, scratch)
		if err != nil {
			return err
		}
	}

	info := workerInfo{Backend: "landlock", Shell: developmentShell(), FileMode: p.fileMode()}
	switch os.Getenv("CHAT_SHELL_BACKEND") {
	case "", "landlock":
		probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := runShell(probeCtx, p.path, p.path, "true", "read-only", "", true, nil, nil)
		cancel()
		if err != nil || out.Status != "succeeded" {
			return errors.New("Landlock worker functional probe failed")
		}
	case "bubblewrap":
		var hosts []string
		for _, host := range strings.Split(os.Getenv("CHAT_SHELL_PACKAGE_HOSTS"), ",") {
			if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
				hosts = append(hosts, host)
			}
		}
		if !validShellDomains(hosts) {
			return errors.New("invalid exact HTTPS package hosts")
		}
		info = workerInfo{Backend: "bubblewrap", FileMode: p.fileMode(), Shell: developmentShell(),
			PersistentHome: true, Loopback: true, PTY: true, PackageProxy: len(hosts) != 0, PackageHosts: hosts}
		p.isolated = &isolatedShell{info: info, state: state, hosts: hosts}
		probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := p.isolated.run(probeCtx, p.path, ".", "test -t 0 && test -d /workspace && test -r /proc/self/status && test ! -e /var/lib/chat-agent", "read-only", true, "probe", &liveShellJob{})
		cancel()
		if err != nil || out.Status != "succeeded" {
			diagnostic := strings.TrimSpace(out.Stderr + "\n" + out.Stdout)
			if len(diagnostic) > 2048 {
				diagnostic = diagnostic[:2048]
			}
			return fmt.Errorf("bubblewrap worker functional probe failed (status=%s): %s; cause=%v", out.Status, diagnostic, err)
		}
	default:
		return errors.New("unsupported configured shell worker backend")
	}
	info.Arch = runtime.GOARCH
	info.MaxSeconds = int(workerMaxJobTime / time.Second)
	info.JobCapacity = shellQueueLimit
	info.LogBytes = shellLogLimit
	info.ReadSlots = 1
	if p.isolated != nil {
		info.ReadSlots = 2
	}
	info.TaskMemoryBytes = 384 << 20
	info.TaskPIDs = 96
	if n, err := strconv.ParseUint(os.Getenv("CHAT_SHELL_TASK_MEMORY_BYTES"), 10, 32); err == nil {
		info.TaskMemoryBytes = n
	}
	if n, err := strconv.ParseUint(os.Getenv("CHAT_SHELL_TASKS_MAX"), 10, 16); err == nil {
		info.TaskPIDs = n
	}
	// The worker must be able to hold every task it admits plus its own
	// reserve. An under-provisioned cgroup makes the kernel OOM-kill a random
	// sibling task instead of the one that went over; refuse to start instead.
	concurrency := workerConcurrency()
	if err := WorkerMemoryBudget(workerMemoryCeiling(), info.TaskMemoryBytes, concurrency); err != nil {
		return err
	}
	shellGate := make(chan struct{}, concurrency)

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/operations", func(w http.ResponseWriter, r *http.Request) {
		session := r.URL.Query().Get("session")
		if r.Header.Get("X-CA-Workspace") != p.workerScope() || !storage.ValidID(session) {
			http.Error(w, "invalid operation scope", http.StatusBadRequest)
			return
		}
		items, err := p.jobs.list(session)
		if err != nil {
			http.Error(w, "operation receipts unavailable", http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(items)
	})
	sessionControl := func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Session string `json:"session"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if r.Header.Get("X-CA-Workspace") != p.workerScope() || json.NewDecoder(r.Body).Decode(&input) != nil || !storage.ValidID(input.Session) {
			http.Error(w, "invalid operation scope", http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/v1/operations/reset" {
			err := p.ResetSessionShell(r.Context(), input.Session)
			switch {
			case errors.Is(err, ErrShellBusy):
				http.Error(w, "shell busy", http.StatusConflict)
			case err != nil:
				http.Error(w, "worker reset failed", http.StatusServiceUnavailable)
			default:
				_, _ = w.Write([]byte(`{"reset":true}`))
			}
			return
		}
		if err := p.jobs.stopSession(r.Context(), input.Session); err != nil {
			http.Error(w, "operations still stopping", http.StatusConflict)
			return
		}
		_, _ = w.Write([]byte("{}"))
	}
	mux.HandleFunc("POST /v1/operations/stop", sessionControl)
	mux.HandleFunc("POST /v1/operations/reset", sessionControl)
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CA-Workspace") != p.workerScope() {
			http.Error(w, "worker workspace config differs from Core", http.StatusForbidden)
			return
		}
		session := r.URL.Query().Get("session")
		if session != "" && !storage.ValidID(session) {
			http.Error(w, "invalid conversation", http.StatusBadRequest)
			return
		}
		state := info
		if disk.TotalBytes != 0 {
			state.Disk = shellDisk(p.path)
		}
		state.Workdir = p.shellCwd(session)
		state.Programs, state.Missing = discoverShellPrograms(true)
		_ = json.NewEncoder(w).Encode(state)
	})
	mux.HandleFunc("POST /v1/shell", func(w http.ResponseWriter, r *http.Request) {
		var call workerCall
		r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if decoder.Decode(&call) != nil || call.Scope != p.workerScope() || !storage.ValidID(call.Session) || (call.ID != "" && !storage.ValidID(call.ID)) {
			http.Error(w, "invalid shell worker call", http.StatusBadRequest)
			return
		}
		raw, err := json.Marshal(call.Args)
		if err != nil {
			http.Error(w, "invalid shell worker arguments", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), workerRequestTimeout(r.URL.Path, call))
		defer cancel()
		ctx = probe.ToolContext(ctx, call.Session, "", call.ID, call.ID)
		// Admit at most workerConcurrency shell calls at once so the memory
		// budget validated at startup actually covers every running task.
		select {
		case shellGate <- struct{}{}:
			defer func() { <-shellGate }()
		case <-ctx.Done():
			http.Error(w, "shell worker is busy", http.StatusServiceUnavailable)
			return
		}
		result, err := p.shell(ctx, raw)
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(workerControlTimeout))
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(result.Output))
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second, ReadTimeout: 3 * time.Second,
		IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		drain, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			_ = server.Close()
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	return nil
}

func claimWorkerSocket(path string) (func(), error) {
	parent := filepath.Dir(path)
	var dir syscall.Stat_t
	if syscall.Lstat(parent, &dir) != nil || dir.Mode&syscall.S_IFMT != syscall.S_IFDIR ||
		dir.Mode&0777 != 0700 || dir.Uid != uint32(os.Geteuid()) {
		return nil, errors.New("shell worker socket directory must be owned and private (0700)")
	}
	lock, err := os.Open(parent)
	if err != nil {
		return nil, err
	}
	release := func() { _ = lock.Close() }
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		release()
		return nil, err
	}
	if err := removeStaleWorkerSocket(path); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func removeStaleWorkerSocket(path string) error {
	var socket syscall.Stat_t
	err := syscall.Lstat(path, &socket)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if socket.Mode&syscall.S_IFMT != syscall.S_IFSOCK || socket.Uid != uint32(os.Geteuid()) {
		return errors.New("shell worker socket path is occupied by an unexpected file")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		_ = conn.Close()
		return errors.New("shell worker is already listening")
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return err
	}
	return os.Remove(path)
}

// workerMemoryCeiling reads the memory.max of this process's cgroup and walks
// up to the first numeric limit (systemd puts the worker in a delegated
// subgroup whose own memory.max is "max"). It returns 0 when no numeric limit
// exists, in which case the memory-budget check is skipped.
func workerMemoryCeiling() uint64 {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		path := filepath.Join("/sys/fs/cgroup", strings.TrimPrefix(line, "0::"))
		for {
			if raw, err := os.ReadFile(filepath.Join(path, "memory.max")); err == nil {
				if value, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil {
					return value
				}
			}
			if path == "/sys/fs/cgroup" {
				return 0
			}
			parent := filepath.Dir(path)
			if parent == path {
				return 0
			}
			path = parent
		}
	}
	return 0
}
