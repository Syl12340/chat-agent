//go:build linux

package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/probe"
	"chat-agent/internal/sandbox"
	"chat-agent/internal/webtools"
)

func TestShellRetainsWorkspaceCwd(t *testing.T) {
	if !sandboxReady() {
		t.Skip("requires non-root Linux with Landlock")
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
		if terminal := read(out.Output, err); terminal.Status != "running" {
			if terminal.Status != "canceled" || terminal.ResourceScope != "task_cgroup" {
				t.Fatalf("unexpected terminal result: %+v", terminal)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("background shell did not reach its canceled state")
}
