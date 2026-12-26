package vmruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"chat-agent/internal/hypercall"
)

const podman = "/usr/bin/podman"

var (
	imageID      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	execTokenSeq atomic.Uint64
)

// OCIConfig is trusted launcher configuration. Every driver holds at most one
// live instance. SocketRoot must be private and outside all guest workspaces.
type OCIConfig struct {
	ImageID    string
	SocketRoot string
	GraphRoot  string
	MemoryMiB  int
	PIDs       int
	DiskMiB    int
	CPUMilli   int
}

type RootlessOCI struct {
	config OCIConfig
	mu     sync.Mutex
	active bool
}

func NewRootlessOCI(config OCIConfig) (*RootlessOCI, error) {
	// The CPU quota is a deployment decision, not a guess: an omitted CPUMilli
	// used to silently become "2 CPUs" regardless of how many guests the host
	// had budgeted for. Fail closed instead; callers must name the quota.
	if config.CPUMilli == 0 {
		return nil, fmt.Errorf("%w: OCI CPU quota (CPUMilli) must be set explicitly", ErrUnavailable)
	}
	if !imageID.MatchString(config.ImageID) || !filepath.IsAbs(config.SocketRoot) || !filepath.IsAbs(config.GraphRoot) ||
		config.MemoryMiB < 128 || config.MemoryMiB > 8192 ||
		config.PIDs < 16 || config.PIDs > 512 || config.DiskMiB < 512 || config.DiskMiB > 16384 ||
		config.CPUMilli < 100 || config.CPUMilli > 16000 {
		return nil, fmt.Errorf("%w: invalid OCI image or resource configuration", ErrUnavailable)
	}
	return &RootlessOCI{config: config}, nil
}

func (d *RootlessOCI) Start(ctx context.Context, broker *hypercall.Broker) (Instance, error) {
	if broker == nil || os.Geteuid() == 0 {
		return nil, fmt.Errorf("%w: OCI driver requires a broker and a dedicated unprivileged service account", ErrUnavailable)
	}
	config := d.config
	info, err := os.Lstat(config.SocketRoot)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 ||
		strings.ContainsAny(config.SocketRoot, ":,\r\n") {
		return nil, fmt.Errorf("%w: missing private socket directory", ErrUnavailable)
	}
	if err := checkGraphRoot(config); err != nil {
		return nil, err
	}
	d.mu.Lock()
	if d.active {
		d.mu.Unlock()
		return nil, fmt.Errorf("%w: OCI instance capacity exhausted", ErrUnavailable)
	}
	d.active = true
	d.mu.Unlock()
	started := false
	var lock *os.File
	defer func() {
		if !started {
			if lock != nil {
				_ = lock.Close()
			}
			d.release()
		}
	}()

	lock, err = os.OpenFile(filepath.Join(config.GraphRoot, ".ca-guest.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, fmt.Errorf("%w: guest store is already in use", ErrUnavailable)
	}
	check := ociCommand(ctx, config.GraphRoot, "info", "--format", "{{.Host.Security.Rootless}} {{.Host.CgroupVersion}} {{.Host.CgroupManager}} {{.Store.GraphDriverName}}")
	out, err := check.Output()
	if err != nil || strings.TrimSpace(string(out)) != "true v2 systemd overlay" {
		return nil, fmt.Errorf("%w: Podman must use rootless OverlayFS and delegated systemd cgroup v2", ErrUnavailable)
	}
	managedOut, err := ociCommand(ctx, config.GraphRoot, "ps", "--all", "--filter", "label=ca.managed=true", "--quiet").Output()
	if err != nil {
		return nil, fmt.Errorf("%w: could not inspect guest store", ErrUnavailable)
	}
	if orphans := strings.Fields(string(managedOut)); len(orphans) > 0 {
		rmArgs := append([]string{"rm", "--force", "--ignore", "--time=2"}, orphans...)
		if err := ociCommand(ctx, config.GraphRoot, rmArgs...).Run(); err != nil {
			return nil, fmt.Errorf("%w: failed to clean orphaned guest containers: %v", ErrUnavailable, err)
		}
	}
	list := ociCommand(ctx, config.GraphRoot, "ps", "--all", "--quiet")
	if out, err := list.Output(); err != nil || len(bytes.TrimSpace(out)) != 0 {
		return nil, fmt.Errorf("%w: the dedicated store must have no existing containers", ErrUnavailable)
	}
	dir, err := os.MkdirTemp(config.SocketRoot, "ca-")
	if err != nil {
		return nil, err
	}
	// Long-lived broker lifetime is owned by Instance.Close, not the Start request.
	closeBroker, err := broker.ListenUnix(context.Background(), dir)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	instance := &ociInstance{
		name: "chat-agent-" + filepath.Base(dir), scope: broker.Scope(), socketDir: dir,
		graphRoot: config.GraphRoot, closeBroker: func() { broker.Revoke(); closeBroker() },
		release: func() { _ = lock.Close(); d.release() },
	}
	cmd := ociCommand(ctx, config.GraphRoot, d.launchArgs(instance.name, dir)...)
	if err := cmd.Run(); err != nil {
		// A canceled client may leave a created container. Keep the capacity
		// reserved if cleanup fails and return its handle for reconciliation.
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cleanupErr := instance.Close(cleanup)
		started = true
		if cleanupErr != nil {
			return instance, errors.Join(ErrUnavailable, err, cleanupErr)
		}
		return nil, errors.Join(ErrUnavailable, err)
	}
	verify := ociCommand(ctx, config.GraphRoot, "exec", instance.name, "/bin/cat",
		"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory.swap.max",
		"/sys/fs/cgroup/pids.max", "/sys/fs/cgroup/cpu.max")
	if out, err := verify.Output(); err != nil || !limitsApplied(out, config) {
		started = true
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := instance.Close(cleanup); err != nil {
			return instance, errors.Join(ErrUnavailable, err)
		}
		return nil, fmt.Errorf("%w: guest init or effective cgroup limits could not be verified", ErrUnavailable)
	}
	started = true
	return instance, nil
}

func limitsApplied(raw []byte, config OCIConfig) bool {
	fields := strings.Fields(string(raw))
	if len(fields) != 5 || fields[1] != "0" {
		return false
	}
	memory, memoryErr := strconv.ParseUint(fields[0], 10, 64)
	pids, pidsErr := strconv.ParseUint(fields[2], 10, 64)
	quota, quotaErr := strconv.ParseUint(fields[3], 10, 64)
	period, periodErr := strconv.ParseUint(fields[4], 10, 64)
	return memoryErr == nil && memory == uint64(config.MemoryMiB)<<20 &&
		pidsErr == nil && pids == uint64(config.PIDs) &&
		quotaErr == nil && periodErr == nil && period >= 1000 && period <= 1000000 &&
		quota == period*uint64(config.CPUMilli)/1000
}

// Bound the complete graph store using a dedicated filesystem. Overlay project
// quota support is not assumed for rootless Podman. Checking the capacity of a
// distinct mounted filesystem keeps live writes inside this budget.
func checkGraphRoot(config OCIConfig) error {
	root := filepath.Clean(config.GraphRoot)
	var own, parent syscall.Stat_t
	var fs syscall.Statfs_t
	if syscall.Lstat(root, &own) != nil || syscall.Stat(filepath.Dir(root), &parent) != nil ||
		own.Mode&syscall.S_IFMT != syscall.S_IFDIR || own.Mode&0077 != 0 || own.Uid != uint32(os.Geteuid()) ||
		own.Dev == parent.Dev || syscall.Statfs(root, &fs) != nil ||
		(fs.Type != 0xef53 && fs.Type != 0x58465342) || fs.Bsize <= 0 || fs.Blocks == 0 ||
		fs.Blocks > (uint64(config.DiskMiB)<<20)/uint64(fs.Bsize) {
		return fmt.Errorf("%w: graph root requires a dedicated private ext4 or XFS mount within the disk budget", ErrUnavailable)
	}
	return nil
}

func (d *RootlessOCI) launchArgs(name, socketDir string) []string {
	config := d.config
	memory := strconv.Itoa(config.MemoryMiB) + "m"
	return []string{
		"run", "--detach", "--name=" + name, "--label=ca.managed=true", "--pull=never", "--http-proxy=false",
		"--userns=host", "--user=0:0", "--network=none", "--pid=private", "--ipc=private",
		"--uts=private", "--cgroupns=private", "--init", "--security-opt=no-new-privileges",
		"--image-volume=ignore", "--no-healthcheck", "--systemd=false",
		"--cap-drop=net_raw", "--cap-drop=mknod", "--log-driver=none",
		"--cpus=" + strconv.FormatFloat(float64(config.CPUMilli)/1000, 'f', -1, 64),
		"--memory=" + memory, "--memory-swap=" + memory, "--pids-limit=" + strconv.Itoa(config.PIDs),
		"--volume=" + socketDir + ":/run/ca:ro,nosuid,nodev,noexec",
		"--entrypoint=/usr/local/bin/ca-guestd", config.ImageID, "idle",
	}
}

func (d *RootlessOCI) release() {
	d.mu.Lock()
	d.active = false
	d.mu.Unlock()
}

func ociCommand(ctx context.Context, root string, args ...string) *exec.Cmd {
	flags := []string{"--remote=false", "--root=" + root, "--storage-driver=overlay",
		"--default-mounts-file=/dev/null", "--events-backend=none"}
	cmd := exec.CommandContext(ctx, podman, append(flags, args...)...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8"}
	for _, key := range []string{"HOME", "USER", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

type ociInstance struct {
	name        string
	scope       hypercall.Scope
	socketDir   string
	graphRoot   string
	closeBroker func()
	release     func()
	mu          sync.Mutex
	running     bool
	closing     bool
	closed      bool
}

func (i *ociInstance) Scope() hypercall.Scope { return i.scope }

func (i *ociInstance) Inspect(ctx context.Context) error {
	i.mu.Lock()
	unavailable := i.closing || i.closed
	i.mu.Unlock()
	if unavailable {
		return ErrDisconnected
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := ociCommand(probeCtx, i.graphRoot, "inspect", "--type=container", "--format={{.State.Running}}", i.name).Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		return errors.Join(ErrDisconnected, err)
	}
	return nil
}

func (i *ociInstance) Shell(ctx context.Context, script string, stdout, stderr io.Writer) (Result, error) {
	if strings.TrimSpace(script) == "" || len(script) > 32<<10 || strings.ContainsRune(script, 0) {
		return Result{}, errors.New("invalid guest shell script")
	}
	i.mu.Lock()
	if i.closing || i.running {
		i.mu.Unlock()
		return Result{}, errors.New("guest is closing or already executing a shell")
	}
	i.running = true
	i.mu.Unlock()
	defer func() {
		i.mu.Lock()
		i.running = false
		i.mu.Unlock()
	}()
	output := &outputLimit{remaining: 1 << 20}
	execToken := fmt.Sprintf("%d-%d", time.Now().UnixNano(), execTokenSeq.Add(1))
	marker := "CA_SHELL_STATUS:" + execToken + ":"
	// The wrapper stays in the guest and reports the child status separately
	// from the OCI invocation. Legacy images already provide /bin/bash.
	const wrapper = `IFS= read -r -d '' script
/bin/bash --noprofile --norc -c "$script" </dev/null
printf '\n%s%d\n' "$1" "$?" >&2`
	status := &guestShellStatus{marker: "\n" + marker, output: output.writer(stderr)}
	cmd := ociCommand(ctx, i.graphRoot, "exec", "--interactive", "--env=CA_EXEC_TOKEN="+execToken, "--workdir=/workspace", i.name, "/bin/bash", "--noprofile", "--norc", "-c", wrapper, "ca-shell", marker)
	cmd.Stdin = strings.NewReader(script)
	cmd.Stdout, cmd.Stderr = output.writer(stdout), status
	err := cmd.Run()
	code, finishErr := status.finish(err == nil)
	result := Result{Truncated: output.remaining == 0}
	if ctx.Err() != nil {
		reapCtx, cancelReap := context.WithTimeout(context.Background(), 5*time.Second)
		reapErr := ociCommand(reapCtx, i.graphRoot, "exec", i.name, "/usr/local/bin/ca-guestd", "reap", execToken).Run()
		inspectErr := i.Inspect(reapCtx)
		cancelReap()
		if reapErr == nil && inspectErr == nil {
			return result, ctx.Err()
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return result, errors.Join(ctx.Err(), ErrDisconnected, reapErr, inspectErr, i.Close(cleanup))
	}
	result.ExitCode = code
	return result, errors.Join(err, finishErr)
}

// Hold at most one trailer's worth of stderr, independent of the user output
// budget. Only a successful wrapper may supply the shell's exit status.
type guestShellStatus struct {
	marker string
	output io.Writer
	tail   []byte
}

func (s *guestShellStatus) Write(p []byte) (int, error) {
	s.tail = append(s.tail, p...)
	if n := len(s.tail) - len(s.marker) - 4; n > 0 {
		if _, err := s.output.Write(s.tail[:n]); err != nil {
			return 0, err
		}
		s.tail = append(s.tail[:0], s.tail[n:]...)
	}
	return len(p), nil
}

func (s *guestShellStatus) finish(exited bool) (int, error) {
	tail := s.tail
	code := 0
	if exited {
		at := bytes.LastIndex(tail, []byte(s.marker))
		if at < 0 || !bytes.HasSuffix(tail, []byte("\n")) {
			_, err := s.output.Write(tail)
			return 0, errors.Join(ErrDisconnected, err)
		}
		parsed, err := strconv.ParseUint(string(tail[at+len(s.marker):len(tail)-1]), 10, 8)
		if err != nil {
			return 0, errors.Join(ErrDisconnected, err)
		}
		code, tail = int(parsed), tail[:at]
	}
	_, err := s.output.Write(tail)
	return code, err
}

func (i *ociInstance) Close(ctx context.Context) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed {
		return nil
	}
	i.closing = true
	// Disable host calls before stopping the guest. During retries the socket is
	// already closed, while the instance slot remains reserved.
	i.closeBroker()
	cmd := ociCommand(ctx, i.graphRoot, "rm", "--force", "--ignore", "--time=2", i.name)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("guest cleanup failed: %w", err)
	}
	_ = os.Remove(i.socketDir)
	i.closed = true
	i.release()
	return nil
}

type outputLimit struct {
	mu        sync.Mutex
	remaining int
}

func (limit *outputLimit) writer(w io.Writer) io.Writer {
	if w == nil {
		w = io.Discard
	}
	return writerFunc(func(p []byte) (int, error) {
		limit.mu.Lock()
		defer limit.mu.Unlock()
		n := min(limit.remaining, len(p))
		if n == 0 {
			return len(p), nil
		}
		if _, err := io.Copy(w, bytes.NewReader(p[:n])); err != nil {
			return 0, err
		}
		limit.remaining -= n
		return len(p), nil
	})
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }
