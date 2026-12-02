//go:build linux

package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

func (s *isolatedShell) run(ctx context.Context, root, cwd, command, mode string, tty bool, session string, job *liveShellJob) (shellResult, error) {
	if err := ctx.Err(); err != nil {
		return shellResult{Status: "canceled"}, nil
	}
	tmp, err := os.MkdirTemp(os.Getenv("CHAT_SHELL_SCRATCH"), "ca-namespace-")
	if err != nil {
		return unavailableShell(), err
	}
	defer os.RemoveAll(tmp)
	home := filepath.Join(s.state, "homes", session)
	if err := os.MkdirAll(home, 0700); err != nil {
		return unavailableShell(), err
	}
	scratch := filepath.Join(tmp, "scratch")
	if err := os.Mkdir(scratch, 0700); err != nil {
		return unavailableShell(), err
	}
	passwd := filepath.Join(tmp, "passwd")
	groupFile := filepath.Join(tmp, "group")
	if err := os.WriteFile(passwd, []byte(fmt.Sprintf("agent:x:%d:%d:Workspace:/home/agent:%s\n", os.Geteuid(), os.Getegid(), s.info.Shell)), 0600); err != nil {
		return unavailableShell(), err
	}
	if err := os.WriteFile(groupFile, []byte(fmt.Sprintf("agent:x:%d:\n", os.Getegid())), 0600); err != nil {
		return unavailableShell(), err
	}
	group, err := newShellGroup()
	if err != nil || group == nil {
		return unavailableShell(), errors.New("isolated jobs require a task cgroup")
	}
	defer group.close()
	groupDir, err := os.Open(group.path)
	if err != nil {
		return unavailableShell(), err
	}
	defer groupDir.Close()
	self, err := os.Executable()
	if err != nil {
		return unavailableShell(), err
	}
	args := []string{"--unshare-user", "--unshare-pid", "--unshare-net", "--unshare-ipc", "--unshare-uts",
		"--disable-userns", "--cap-drop", "ALL", "--die-with-parent", "--clearenv",
		"--hostname", "ca-workspace", "--proc", "/proc", "--dev", "/dev",
		"--tmpfs", "/run", "--tmpfs", "/tmp", "--bind", scratch, "/scratch",
		"--ro-bind", self, "/ca-namespace-entry",
		"--ro-bind", passwd, "/etc/passwd", "--ro-bind", groupFile, "/etc/group",
		"--ro-bind-try", "/etc/ssl/certs", "/etc/ssl/certs", "--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache"}
	for _, path := range readOnlyPaths {
		args = append(args, "--ro-bind-try", path, path)
	}
	bind := "--ro-bind"
	if mode == "workspace-write" {
		bind = "--bind"
	}
	args = append(args, bind, root, "/workspace", bind, home, "/home/agent", "--chdir", filepath.Join("/workspace", filepath.FromSlash(cwd)))
	env := []string{"PATH", "/home/agent/.local/bin:" + shellPATH, "HOME", "/home/agent", "TMPDIR", "/tmp", "LANG", "C.UTF-8",
		"GOMAXPROCS", "2", "GOTOOLCHAIN", "local", "GOCACHE", "/home/agent/.cache/go-build",
		"GOMODCACHE", "/home/agent/.cache/go-mod", "PIP_DISABLE_PIP_VERSION_CHECK", "1", "GIT_TERMINAL_PROMPT", "0",
		"npm_config_prefix", "/home/agent/.local", "npm_config_cache", "/home/agent/.cache/npm",
		"XDG_CACHE_HOME", "/home/agent/.cache", "XDG_CONFIG_HOME", "/home/agent/.config"}
	if tty {
		env = append(env, "TERM", "xterm")
	} else {
		env = append(env, "TERM", "dumb", "PAGER", "cat", "GIT_PAGER", "cat", "NO_COLOR", "1")
		args = append(args, "--new-session")
	}
	network := "isolated_loopback"
	// The root filesystem only contains the dedicated proxy socket when
	// the operator has configured permitted package hosts.
	if len(s.hosts) != 0 {
		socket := filepath.Join(tmp, "packages.sock")
		closeProxy, err := startPackageProxy(ctx, socket, s.hosts)
		if err != nil {
			return unavailableShell(), err
		}
		defer closeProxy()
		args = append(args, "--ro-bind", socket, "/run/ca-packages.sock")
		env = append(env, "CA_NAMESPACE_PACKAGE_BRIDGE", "1")
		network = "approved_package_https_proxy"
	}
	for i := 0; i < len(env); i += 2 {
		args = append(args, "--setenv", env[i], env[i+1])
	}
	args = append(args, "--", "/ca-namespace-entry", NamespaceEntryMarker)
	command = "if [ -r \"$HOME/.config/chat-agent/env.sh\" ]; then . \"$HOME/.config/chat-agent/env.sh\"; fi\ntrap 'pwd -P > /scratch/.ca-cwd' EXIT\n" + command
	args = append(args, s.info.Shell, "-c", command)
	bwrap := os.Getenv("CHAT_SHELL_BWRAP")
	if bwrap == "" {
		bwrap = "/usr/bin/bwrap"
	}
	if !filepath.IsAbs(bwrap) {
		return unavailableShell(), errors.New("bubblewrap path must be absolute")
	}
	cmd := exec.CommandContext(ctx, bwrap, args...)
	cmd.Dir, cmd.Env = "/", []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(groupDir.Fd()), Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = group.kill
	cmd.WaitDelay = time.Second
	stdout := cappedOutput{limit: shellCapture, keepTail: true}
	stderr := cappedOutput{limit: shellCapture, keepTail: true}
	cmd.Stdout = io.MultiWriter(&stdout, job.writer(false))
	cmd.Stderr = io.MultiWriter(&stderr, job.writer(true))
	var runErr error
	if tty {
		runErr = runPTY(cmd, group, job)
	} else {
		runErr = cmd.Run()
	}
	if cmd.Process == nil && ctx.Err() == nil {
		return unavailableShell(), fmt.Errorf("start namespace runner: %w", runErr)
	}
	out := shellResult{Status: "succeeded", ResourceScope: "worker_task_cgroup", Network: network,
		Stdout: shellText(stdout.String()), Stderr: shellText(stderr.String()),
		StdoutBytes: stdout.total, StderrBytes: stderr.total,
		Truncated: stdout.total > len(stdout.buf) || stderr.total > len(stderr.buf)}
	if stdout.total > 16<<10 {
		out.StdoutTail = shellText(string(stdout.tail))
	}
	if stderr.total > 16<<10 {
		out.StderrTail = shellText(string(stderr.tail))
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		out.Status = "timed_out"
	case ctx.Err() != nil:
		out.Status = "canceled"
	case runErr != nil && strings.HasPrefix(out.Stderr, "bwrap: "):
		out.Status = "SANDBOX_UNAVAILABLE"
	case runErr != nil:
		out.Status = "failed"
		out.PolicyDenied = classifyShellDenial(out.Stderr, false)
	}
	if out.Status == "succeeded" || out.Status == "failed" {
		out.NextCwd = nextShellCwd(scratch, "/workspace")
	}
	if cmd.ProcessState != nil {
		if code := cmd.ProcessState.ExitCode(); code >= 0 {
			out.ExitCode = &code
		}
	}
	return out, nil
}

func ptyIoctl(fd uintptr, request uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

func runPTY(cmd *exec.Cmd, group *shellGroup, job *liveShellJob) error {
	const (
		getPTYNumber = 0x80045430 // TIOCGPTN
		unlockPTY    = 0x40045431 // TIOCSPTLCK
	)
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer master.Close()
	raw, err := master.SyscallConn()
	if err != nil {
		return err
	}
	var number, unlock uint32
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = ptyIoctl(fd, unlockPTY, unsafe.Pointer(&unlock))
		if ioctlErr == nil {
			ioctlErr = ptyIoctl(fd, getPTYNumber, unsafe.Pointer(&number))
		}
	}); err != nil || ioctlErr != nil {
		return errors.Join(err, ioctlErr)
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return err
	}
	defer slave.Close()
	output := cmd.Stdout
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr.Setsid, cmd.SysProcAttr.Setctty = true, true
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = slave.Close()
	job.mu.Lock()
	job.input = func(text string) error {
		var written int
		var writeErr error
		err := raw.Write(func(fd uintptr) bool {
			written, writeErr = syscall.Write(int(fd), []byte(text))
			return true
		})
		if err != nil || writeErr != nil || written != len(text) {
			return fmt.Errorf("terminal accepted %d of %d bytes", max(0, written), len(text))
		}
		return nil
	}
	job.mu.Unlock()
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(output, master)
		close(drained)
	}()
	runErr := cmd.Wait()
	job.mu.Lock()
	job.input = nil
	job.mu.Unlock()
	_ = group.kill()
	select {
	case <-drained:
	case <-time.After(time.Second):
		_ = master.Close()
		<-drained
	}
	return runErr
}

// The mounted executable only bridges this namespace's loopback port to the
// one data socket. The mounted binary has no control socket or host mounts.
func RunNamespaceEntry(argv []string) int {
	if len(argv) < 1 {
		return 70
	}
	syscall.Umask(0077)
	for resource, limit := range map[int]uint64{
		syscall.RLIMIT_CORE: 0, syscall.RLIMIT_FSIZE: 256 << 20, syscall.RLIMIT_NOFILE: 1024,
	} {
		if err := syscall.Setrlimit(resource, &syscall.Rlimit{Cur: limit, Max: limit}); err != nil {
			fmt.Fprintln(os.Stderr, "sandbox execution limits unavailable")
			return 70
		}
	}
	var proxyEnv []string
	if os.Getenv("CA_NAMESPACE_PACKAGE_BRIDGE") == "1" {
		proxyURL, stop, err := startNamespaceBridge(context.Background(), "/run/ca-packages.sock")
		if err != nil {
			fmt.Fprintln(os.Stderr, "package proxy bridge unavailable")
			return 70
		}
		defer stop()
		proxyEnv = []string{"HTTPS_PROXY=" + proxyURL, "https_proxy=" + proxyURL,
			"NO_PROXY=localhost,127.0.0.1,::1", "no_proxy=localhost,127.0.0.1,::1"}
	}
	// Ctrl-C goes to the terminal foreground group. Keep the bridge alive
	// while the shell or its foreground command handles that signal.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, syscall.SIGINT)
	defer signal.Stop(interrupts)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), proxyEnv...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			return exit.ExitCode()
		}
		return 1
	}
	return 0
}
