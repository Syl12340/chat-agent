//go:build linux

package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"chat-agent/internal/sandbox"
)

// canExecute reports whether a confused-deputy run is even possible here. The
// service account is what makes process-level restrictions meaningful.
func canExecute() bool { return os.Geteuid() != 0 }

// sandboxReady reports whether real confinement is available.
func sandboxReady() bool {
	return runtime.GOARCH == "amd64" && canExecute() && sandbox.Probe().ABI >= 4
}

// readOnlyPaths are the system directories a confined command may read. Writes
// are granted only for the workspace, so a command that needs to change
// something outside it fails instead of succeeding quietly.
var readOnlyPaths = []string{"/usr", "/bin", "/sbin", "/lib", "/lib64"}

func openText(root *os.Root, path string) (*os.File, error) {
	return root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}

type cappedOutput struct {
	limit    int
	buf      []byte
	tail     []byte
	keepTail bool
	total    int
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	b.total += len(p)
	room := b.limit - len(b.buf)
	if room > 0 {
		b.buf = append(b.buf, p[:min(len(p), room)]...)
	}
	if b.keepTail {
		const tailLimit = 12 << 10
		if len(p) >= tailLimit {
			b.tail = append(b.tail[:0], p[len(p)-tailLimit:]...)
		} else {
			if excess := len(b.tail) + len(p) - tailLimit; excess > 0 {
				b.tail = append(b.tail[:0], b.tail[excess:]...)
			}
			b.tail = append(b.tail, p...)
		}
	}
	return len(p), nil
}

func (b *cappedOutput) String() string { return string(b.buf) }

func runAction(ctx context.Context, dir string, argv []string) (string, string) {
	if !canExecute() {
		return "", "SANDBOX_UNAVAILABLE"
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "HOME=/nonexistent"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	var output cappedOutput
	output.limit = limit
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	status := "succeeded"
	if ctx.Err() != nil {
		status = "canceled"
	} else if err != nil {
		status = "failed"
	}
	return strings.ToValidUTF8(output.String(), "\uFFFD"), status
}

// runShell runs one command line inside the Landlock sandbox.
//
// The command is handed to /bin/sh on purpose: a terminal is what makes the
// capability useful, and the boundary is the filesystem policy, not the
// characters in the string. If confinement is unavailable the command does not
// run at all -- an unconfined shell would be a different product.
func runShell(ctx context.Context, root, dir, command, mode, input string, strong bool, web *shellWebAccess, job *liveShellJob) (shellResult, error) {
	if !sandboxReady() {
		return unavailableShell(), nil
	}
	self, err := os.Executable()
	if err != nil {
		return unavailableShell(), err
	}
	// A private scratch directory is the only write sink in read-only mode. The
	// exact directory, not all of /tmp, is admitted to Landlock and is removed
	// after the command exits.
	tmp, err := os.MkdirTemp(os.Getenv("CHAT_SHELL_SCRATCH"), "chat-agent-sandbox-")
	if err != nil {
		return unavailableShell(), err
	}
	defer os.RemoveAll(tmp)
	home := tmp + "/home"
	if err := os.Mkdir(home, 0700); err != nil {
		return unavailableShell(), err
	}
	argv := []string{self, sandbox.Marker}
	for _, path := range readOnlyPaths {
		// Minimal distributions do not always have /sbin or /lib64. Missing
		// optional system roots must not make an otherwise enforceable sandbox
		// unavailable.
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			argv = append(argv, "--ro", path)
		}
	}
	argv = append(argv, "--ro", root)
	if input != "" {
		argv = append(argv, "--ro", input)
	}
	// /dev/null is a write sink that every shell expects; writing existing device
	// files has to work even though nothing under /dev may be created.
	argv = append(argv, "--rwfile", "/dev/null", "--rw", tmp)
	if mode == "workspace-write" {
		argv = append(argv, "--rw", root)
	} else if mode != "read-only" {
		return unavailableShell(), errors.New("unsupported sandbox mode")
	}
	if input == "" {
		command = "trap 'pwd -P > \"$TMPDIR/.ca-cwd\"' EXIT\n" + command
	}
	shell := shellExecutable
	if input == "" {
		shell = developmentShell()
	}
	argv = append(argv, "--no-network", "--", shell, "-c", command)

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + shellPATH, "LANG=C.UTF-8", "HOME=" + home, "TMPDIR=" + tmp, "GOTOOLCHAIN=local", "GOMAXPROCS=2"}
	for _, key := range []string{"XDG_CACHE_HOME", "GOCACHE", "GOMODCACHE", "PIP_CACHE_DIR", "NPM_CONFIG_CACHE"} {
		cmd.Env = append(cmd.Env, key+"="+filepath.Join(tmp, strings.ToLower(key)))
	}
	if mode == "workspace-write" && input == "" {
		cache := filepath.Join(root, ".ca-cache")
		for _, pair := range [][2]string{{"XDG_CACHE_HOME", "xdg"}, {"GOCACHE", "go-build"}, {"GOMODCACHE", "go-mod"}, {"PIP_CACHE_DIR", "pip"}, {"NPM_CONFIG_CACHE", "npm"}} {
			cmd.Env = append(cmd.Env, pair[0]+"="+filepath.Join(cache, pair[1]))
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	group, err := newShellGroup()
	if err != nil {
		return unavailableShell(), err
	}
	if strong && group == nil {
		return unavailableShell(), errors.New("background shell requires a configured task cgroup")
	}
	if group != nil {
		defer group.close()
		cmd.Env = append(cmd.Env, sandbox.TaskCgroupEnv+"="+group.path)
	}
	cmd.Cancel = func() error {
		if group != nil {
			_ = group.kill()
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	stdout := cappedOutput{limit: shellCapture, keepTail: input == ""}
	stderr := cappedOutput{limit: shellCapture, keepTail: input == ""}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if job != nil {
		cmd.Stdout = io.MultiWriter(cmd.Stdout, job.writer(false))
		cmd.Stderr = io.MultiWriter(cmd.Stderr, job.writer(true))
	}
	var runErr error
	if web == nil {
		runErr = cmd.Run()
	} else {
		setupErr, err := web.run(ctx, cmd, tmp)
		if setupErr != nil {
			return unavailableShell(), setupErr
		}
		runErr = err
	}
	out := shellResult{Status: "succeeded", Stdout: shellText(stdout.String()), Stderr: shellText(stderr.String()),
		StdoutBytes: stdout.total, StderrBytes: stderr.total, Truncated: stdout.total > len(stdout.buf) || stderr.total > len(stderr.buf)}
	if stdout.total > 16<<10 {
		out.StdoutTail = shellText(string(stdout.tail))
	}
	if stderr.total > 16<<10 {
		out.StderrTail = shellText(string(stderr.tail))
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		out.Status = "timed_out"
	} else if ctx.Err() != nil {
		out.Status = "canceled"
	} else if runErr != nil {
		out.Status = "failed"
	}
	var exitErr *exec.ExitError
	switch {
	case errors.As(runErr, &exitErr):
		if code := exitErr.ExitCode(); code >= 0 {
			out.ExitCode = &code
		}
	case runErr == nil:
		zero := 0
		out.ExitCode = &zero
	case cmd.Process == nil && ctx.Err() == nil:
		return unavailableShell(), fmt.Errorf("start confined shell: %w", runErr)
	}
	if strings.HasPrefix(out.Stderr, "CA_SANDBOX_SETUP: ") && exitErr != nil && exitErr.ExitCode() == 70 {
		out.Status = "SANDBOX_UNAVAILABLE"
	}
	if web != nil && cmd.Process != nil && out.Status != "SANDBOX_UNAVAILABLE" {
		out.Network = "public_web_broker"
		if len(web.domains) != 0 {
			out.Network = "approved_https_download"
		}
	}
	if input == "" && out.Status == "succeeded" {
		out.NextCwd = nextShellCwd(tmp, root)
	}
	if out.Status == "failed" {
		out.PolicyDenied = classifyShellDenial(out.Stderr, web == nil)
	}
	if group != nil {
		out.ResourceScope = "task_cgroup"
	} else {
		out.ResourceScope = "process_limits_and_service_cgroup"
	}
	return out, nil
}

func developmentShell() string {
	const bash = "/usr/bin/bash"
	if info, err := os.Stat(bash); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
		return bash
	}
	return shellExecutable
}

// sandboxStatus describes the enforcement available to this plugin.
func sandboxStatus() string { return sandbox.Describe() }

func nextShellCwd(tmp, workspace string) string {
	dir, err := os.OpenRoot(tmp)
	if err != nil {
		return ""
	}
	defer dir.Close()
	file, err := openText(dir, ".ca-cwd")
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return ""
	}
	value, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(value) > 4096 {
		return ""
	}
	path := strings.TrimSuffix(string(value), "\n")
	rel, err := filepath.Rel(workspace, path)
	if err != nil || len(rel) > 256 || !allowedPath(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}
