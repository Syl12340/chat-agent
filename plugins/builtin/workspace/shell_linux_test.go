//go:build linux

package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/sandbox"
	"chat-agent/internal/webtools"
)

// Exercise the Linux terminal pump on hosts without a delegated cgroup.
// Only the fixed read/printf fixture runs here, never a user command.
func TestShellPTY(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	job := &liveShellJob{}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `read line; printf "received=%s" "$line"`)
	cmd.Stdout = job.writer(false)
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	group := &shellGroup{path: t.TempDir()}
	done := make(chan error, 1)
	go func() { done <- runPTY(cmd, group, job) }()
	for {
		job.mu.Lock()
		send := job.input
		job.mu.Unlock()
		if send != nil {
			if err := send("hello\n"); err != nil {
				t.Fatal(err)
			}
			break
		}
		select {
		case err := <-done:
			t.Fatalf("PTY exited before input: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var received shellResult
	job.addOutput(&received)
	if !strings.Contains(received.Stdout, "received=hello") || job.input != nil {
		t.Fatalf("lost terminal input or retained stale handle: %q", received.Stdout)
	}
}

func TestShellRetainsWorkspaceCwd(t *testing.T) {
	if !sandboxReady() {
		t.Skipf("requires non-root Linux with Landlock ABI >= 4, got %+v", sandbox.Probe())
	}
	p, root := open(t)
	if err := os.Mkdir(filepath.Join(root, "build"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ session, operation, command, want string }{
		{"first", "enter", "cd build", "build"},
		{"first", "readback", "printf %s \"${PWD##*/}\"", "build"},
		{"second", "separate", ":", "."},
	} {
		ctx := probe.ToolContext(context.Background(), tc.session, "role", tc.operation, tc.operation)
		raw, _ := json.Marshal(shellRequest{Workspace: "server", Mode: "read-only", Command: tc.command})
		result, err := p.shell(ctx, raw)
		var receipt shellResult
		if err != nil || json.Unmarshal([]byte(result.Output), &receipt) != nil || receipt.Status != "succeeded" || receipt.NextCwd != tc.want {
			t.Fatalf("%s: %s %v", tc.operation, result.Output, err)
		}
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == NamespaceEntryMarker {
		os.Exit(RunNamespaceEntry(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == WorkerMarker {
		if err := RunShellWorker(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == sandbox.Marker {
		policy, argv, err := sandbox.ParseArgs(os.Args[2:])
		if err == nil {
			err = sandbox.Run(policy, argv)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "CA_SANDBOX_SETUP:", err)
			os.Exit(70)
		}
	}
	os.Exit(m.Run())
}

// Opt-in smoke test for a dedicated delegated test cgroup. No production
// socket, workspace, package hosts or persisted home is used.
func TestIsolatedShellWorker(t *testing.T) {
	if os.Getenv("CA_TEST_ISOLATED_WORKER") != "1" || !shellJobsConfigured() {
		t.Skip("needs delegated temporary service")
	}
	p, root := open(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	socket := filepath.Join(dir, "control.sock")
	cmd := exec.CommandContext(t.Context(), self, WorkerMarker)
	cmd.Env = []string{"PATH=" + shellPATH, "CHAT_WORKSPACE_ROOT=" + root, "CHAT_SHELL_WORKER_STATE=" + filepath.Join(dir, "state"),
		"CHAT_SHELL_WORKER_LISTEN=" + socket, "CHAT_SHELL_BACKEND=bubblewrap", "CHAT_SHELL_BWRAP=" + os.Getenv("CHAT_SHELL_BWRAP"),
		"CHAT_SHELL_CGROUP_ROOT=" + os.Getenv("CHAT_SHELL_CGROUP_ROOT"), "CHAT_SHELL_TASK_MEMORY_BYTES=134217728"}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	}()
	if err := p.ConfigureWorker(socket); err != nil {
		t.Fatal(err)
	}
	const sid = "worker-session"
	for deadline := time.Now().Add(8 * time.Second); ; {
		if _, err := p.worker.info(t.Context(), sid); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	call := func(id string, request shellRequest) shellResult {
		t.Helper()
		request.Workspace = "server"
		ctx := probe.ToolContext(t.Context(), sid, "role", id, id)
		raw, _ := json.Marshal(request)
		res, err := p.shell(ctx, raw)
		var got shellResult
		if err != nil || json.Unmarshal([]byte(res.Output), &got) != nil {
			t.Fatalf("operation %s: %v %s", id, err, res.Output)
		}
		return got
	}
	if got := call("enter", shellRequest{Command: "mkdir work && cd work"}); got.Status != "succeeded" || got.NextCwd != "work" {
		t.Fatalf("enter: %+v", got)
	}
	if got := call("fail", shellRequest{Command: "cd .. && false"}); got.Status != "failed" {
		t.Fatalf("failure: %+v", got)
	}
	if info, err := p.worker.info(t.Context(), sid); err != nil || info.Workdir != "work" {
		t.Fatalf("cwd changed after failure: %s, %v", info.Workdir, err)
	}
	if got := call("wait", shellRequest{Command: "sleep 25", Background: true}); got.Status != "running" {
		t.Fatalf("background: %+v", got)
	}
	if err := p.ResetSessionShell(t.Context(), sid); !errors.Is(err, ErrShellBusy) {
		t.Fatalf("active reset: %v", err)
	}
	if queued := call("next", shellRequest{Command: "pwd; printf '%070000d' 0; printf FINISHED", TimeoutSeconds: 3900}); queued.Status != "queued" {
		t.Fatalf("queue: %+v", queued)
	}
	if queued := call("skip", shellRequest{Command: "touch SHOULD_NOT_EXIST"}); queued.Status != "queued" {
		t.Fatal("queue bypassed")
	}
	call("skip-cancel", shellRequest{Action: "cancel", OperationID: "skip"})
	got := call("stop", shellRequest{Action: "cancel", OperationID: "wait"})
	for deadline := time.Now().Add(4 * time.Second); got.Status == "cancel_requested" && time.Now().Before(deadline); {
		time.Sleep(40 * time.Millisecond)
		got = call("check", shellRequest{Action: "status", OperationID: "wait"})
	}
	if got.Status != "canceled" {
		t.Fatalf("cancel: %+v", got)
	}
	for _, id := range []string{"skip", "next"} {
		for deadline := time.Now().Add(5 * time.Second); ; {
			res := call("lookup", shellRequest{Action: "status", OperationID: id})
			if res.Status == "queued" || res.Status == "running" || res.Status == "cancel_requested" {
				if time.Now().After(deadline) {
					t.Fatal("stuck in queue", id)
				}
				time.Sleep(30 * time.Millisecond)
				continue
			}
			if id == "skip" && res.Status != "canceled" || id == "next" && (res.Status != "succeeded" || !strings.HasPrefix(res.Stdout, "/workspace/work")) {
				t.Fatal("incorrect queued job", id, res.Status)
			}
			break
		}
	}
	if page := call("long-log", shellRequest{Action: "status", OperationID: "next", Offset: 69999}); !strings.HasSuffix(page.Stdout, "FINISHED") || page.Truncated {
		t.Fatal("long log inaccessible", page.Status)
	}

	if err := p.ResetSessionShell(t.Context(), sid); err != nil {
		t.Fatal(err)
	}
	if got := call("verify", shellRequest{Command: "pwd && test -d work && test ! -f work/SHOULD_NOT_EXIST", Mode: "read-only"}); got.Status != "succeeded" || strings.TrimSpace(got.Stdout) != "/workspace" {
		t.Fatalf("reset: %+v", got)
	}
}

func TestConfinedShellUsesActualEnvironmentAndPersistsResult(t *testing.T) {
	if !sandboxReady() {
		t.Skip("test must run on non-root Linux with the required Landlock ABI")
	}
	p, root := open(t)
	ctx := probe.ToolContext(context.Background(), "shell-session", "test-role", "shell-call", "shell-check")
	read := func(result string, err error) shellResult {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		var got shellResult
		if err := json.Unmarshal([]byte(result), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	request := shellRequest{Workspace: "server", Command: `printf test > "$HOME/scratch"; cat "$HOME/scratch"; printf diagnostic >&2; touch protected`, Mode: "read-only"}
	raw, _ := json.Marshal(request)
	// Marshal includes zero-valued fields because this fixture calls the handler.
	out, err := p.shell(ctx, raw)
	got := read(out.Output, err)
	if got.Status != "failed" || got.Stdout != "test" || !strings.Contains(got.Stderr, "diagnostic") ||
		got.ExitCode == nil || *got.ExitCode == 0 {
		t.Fatalf("unexpected confined result: %+v", got)
	}
	if _, err := os.Stat(root + "/protected"); !os.IsNotExist(err) {
		t.Fatalf("read-only wrote into the workspace: %v", err)
	}
	out, err = p.shell(ctx, json.RawMessage(`{"workspace":"server","action":"status","operation_id":"shell-check"}`))
	if saved := read(out.Output, err); saved.Stdout != got.Stdout || saved.Status != got.Status {
		t.Fatalf("persisted receipt differs: %+v", saved)
	}
	foreign := probe.ToolContext(context.Background(), "another-session", "test-role", "check", "foreign-check")
	out, err = p.shell(foreign, json.RawMessage(`{"workspace":"server","action":"status","operation_id":"shell-check"}`))
	if other := read(out.Output, err); other.Status != "outcome_unknown" || other.Stdout != "" {
		t.Fatalf("a different conversation saw the receipt: %+v", other)
	}
	timed := probe.ToolContext(t.Context(), "shell-session", "test-role", "time-limit", "timed-shell")
	out, err = p.shell(timed, json.RawMessage(`{"workspace":"server","command":"sleep 20","timeout_seconds":1}`))
	if got := read(out.Output, err); got.Status != "timed_out" {
		t.Fatalf("deadline did not settle the job: %+v", got)
	}
	if os.Getenv("CA_SHELL_LIVE_CHECK") == "1" {
		client, err := webtools.New(webtools.Config{Enabled: true, AllowHTTP: true, AllowedHosts: []string{"example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		p.SetWeb(client)
		ctx = probe.ToolContext(context.Background(), "shell-session", "test-role", "shell-web-call", "shell-web-check")
		request := shellRequest{Workspace: "server", Mode: "read-only", WebAccess: true, Command: `
set -eu
test -x "$TMPDIR/ca-web"
if python3 -c 'import socket; socket.socket()' 2>/dev/null; then exit 50; fi
"$TMPDIR/ca-web" fetch http://example.com/ | python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["code"] == "OK"; print(r["result"]["page_id"]); assert "Example Domain" in r["result"]["content"]'
for n in 1 2 3 4 5; do
	if "$TMPDIR/ca-web" fetch https://example.net/ > "$TMPDIR/response"; then exit 51; fi
	grep -q POLICY_DENIED "$TMPDIR/response"
done
if "$TMPDIR/ca-web" fetch https://example.com/ > "$TMPDIR/response"; then exit 52; fi
grep -q WEB_BUDGET_EXHAUSTED "$TMPDIR/response"
`}
		raw, _ = json.Marshal(request)
		if reason := shellApprovalReason(raw); reason == "" {
			t.Fatal("outbound shell operation did not request approval")
		}
		out, err = p.shell(ctx, raw)
		got := read(out.Output, err)
		if got.Status != "succeeded" || got.Network != "public_web_broker" {
			t.Fatalf("web broker failed: %+v", got)
		}
		if page, found := client.Observations().Get("shell-session", strings.TrimSpace(got.Stdout)); !found || !strings.Contains(page.Content, "Example Domain") {
			t.Fatalf("broker observation was not stored for the conversation")
		}
		args := json.RawMessage(`{"workspace":"server","url":"https://example.com/","path":"input.html"}`)
		if _, err := p.download(ctx, args); err != nil {
			t.Fatal(err)
		}
		if _, err := p.download(ctx, args); err == nil || !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("download replaced the original: %v", err)
		}
		ctx = probe.ToolContext(context.Background(), "shell-session", "test-role", "process-input", "shell-process")
		out, err = p.shell(ctx, json.RawMessage(`{"workspace":"server","command":"grep -o 'Example Domain' input.html | head -1 > report.txt","mode":"workspace-write"}`))
		if result := read(out.Output, err); result.Status != "succeeded" {
			t.Fatalf("could not process downloaded input: %+v", result)
		}
		shared, err := p.share(ctx, json.RawMessage(`{"workspace":"server","path":"report.txt"}`))
		if err != nil {
			t.Fatal(err)
		}
		var offer struct {
			SHA256 string `json:"sha256"`
		}
		if err := json.Unmarshal([]byte(shared.Output), &offer); err != nil || offer.SHA256 == "" {
			t.Fatalf("missing artifact digest: %v", err)
		}
		file, _, _, _, err := OpenDownload(root, "report.txt", offer.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		body, err := io.ReadAll(file)
		if err != nil || string(body) != "Example Domain\n" {
			t.Fatalf("unexpected artifact: %q %v", body, err)
		}
	}
	if os.Getenv("CHAT_SHELL_CGROUP_ROOT") == "" {
		return
	}
	ctx = probe.ToolContext(context.Background(), "shell-session", "test-role", "background-call", "shell-background")
	waitCtx, cancelWait := context.WithCancel(ctx)
	out, err = p.shell(waitCtx, json.RawMessage(`{"workspace":"server","command":"printf ready > background-started; printf progress; printf error >&2; sleep 30","mode":"workspace-write"}`))
	cancelWait()
	if started := read(out.Output, err); started.Status != "running" || started.Stdout != "progress" || started.Stderr != "error" {
		t.Fatalf("foreground wait should return a live job with output: %+v", started)
	}
	started := false
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if body, err := os.ReadFile(root + "/background-started"); err == nil && string(body) == "ready" {
			started = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !started {
		t.Fatal("background runner never reached the confined command")
	}
	out, err = p.shell(ctx, json.RawMessage(`{"workspace":"server","action":"status","operation_id":"shell-background","stdout_offset":8,"stderr_offset":0}`))
	if view := read(out.Output, err); view.Status != "running" || view.Stdout != "" || view.Stderr != "error" {
		t.Fatalf("expected independent cursors after the caller left: %+v", view)
	}
	out, err = p.shell(ctx, json.RawMessage(`{"workspace":"server","action":"cancel","operation_id":"shell-background"}`))
	if stopping := read(out.Output, err); stopping.Status != "cancel_requested" {
		t.Fatalf("could not request cancellation: %+v", stopping)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		out, err = p.shell(ctx, json.RawMessage(`{"workspace":"server","action":"status","operation_id":"shell-background"}`))
		if terminal := read(out.Output, err); terminal.Status != "running" && terminal.Status != "cancel_requested" {
			if terminal.Status != "canceled" || terminal.ResourceScope != "task_cgroup" {
				t.Fatalf("unexpected terminal result: %+v", terminal)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background shell did not reach its canceled state")
}
