//go:build linux

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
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
	parent, err := os.Stat(filepath.Dir(socket))
	if err != nil || !parent.IsDir() || parent.Mode().Perm() != 0700 {
		return errors.New("shell worker socket directory must be private (0700)")
	}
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
			PersistentHome: true, Loopback: true, PTY: true, PackageProxy: len(hosts) != 0}
		p.isolated = &isolatedShell{info: info, state: state, hosts: hosts}
		probeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := p.isolated.run(probeCtx, p.path, ".", "test -t 0 && test -d /workspace && test -r /proc/self/status && test ! -e /var/lib/chat-agent", "read-only", true, "probe", &liveShellJob{})
		cancel()
		if err != nil || out.Status != "succeeded" {
			return errors.New("bubblewrap worker functional probe failed; verify namespace policy, PTY and cgroup permissions")
		}
	default:
		return errors.New("unsupported configured shell worker backend")
	}

	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-CA-Workspace") != p.workerScope() {
			http.Error(w, "worker workspace config differs from Core", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(info)
	})
	mux.HandleFunc("POST /v1/shell", func(w http.ResponseWriter, r *http.Request) {
		var call workerCall
		r.Body = http.MaxBytesReader(w, r.Body, 40<<10)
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
		ctx := probe.ToolContext(r.Context(), call.Session, "", call.ID, call.ID)
		result, err := p.shell(ctx, raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(result.Output))
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second, ReadTimeout: 3 * time.Second,
		WriteTimeout: 12 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 8192}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
