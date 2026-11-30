//go:build linux

package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	limit int
	buf   []byte
	total int
}

func (b *cappedOutput) Write(p []byte) (int, error) {
	b.total += len(p)
	room := b.limit - len(b.buf)
	if room > 0 {
		b.buf = append(b.buf, p[:min(len(p), room)]...)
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
func runShell(ctx context.Context, root, dir, command, mode, input string, strong bool, web *shellWebAccess) (shellResult, error) {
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
	tmp, err := os.MkdirTemp("", "chat-agent-sandbox-")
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
	argv = append(argv, "--no-network", "--", shellExecutable, "-c", command)

	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + shellPATH, "LANG=C.UTF-8", "HOME=" + home, "TMPDIR=" + tmp}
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
	stdout, stderr := cappedOutput{limit: shellCapture}, cappedOutput{limit: shellCapture}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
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
		out.Network = "public_https_broker"
	}
	if group != nil {
		out.ResourceScope = "task_cgroup"
	} else {
		out.ResourceScope = "process_limits_and_service_cgroup"
	}
	return out, nil
}

// sandboxStatus describes the enforcement available to this plugin.
func sandboxStatus() string { return sandbox.Describe() }
