package workspace

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestWslWorkerScope(t *testing.T) {
	for root, ok := range map[string]bool{
		"//wsl.localhost/CA-1/srv/chat-agent/workspace": true,
		"//wsl$/CA-1/srv/chat-agent/workspace":          true,
		"//wsl$/CA-2/srv/chat-agent/workspace":          false,
		"//wsl$/CA-1/mnt/c":                             false,
		"wsl$/CA-1/srv/chat-agent/workspace":            false,
		"//wsl$/CA-1/srv/chat-agent/workspace/../other": false,
	} {
		if wslWorkspaceMatches(root, "CA-1") != ok {
			t.Fatal(root)
		}
	}
}

func TestQueueAllowsIndependentReadersBeforeWriter(t *testing.T) {
	makeJob := func(session string, reader bool) *liveShellJob {
		return &liveShellJob{ready: make(chan struct{}), session: session, shared: reader}
	}
	first, second, writer, last := makeJob("a", true), makeJob("b", true), makeJob("a", false), makeJob("c", true)
	j := shellJobs{active: map[string]*liveShellJob{"1": first, "2": second, "3": writer, "4": last}, queue: []*liveShellJob{first, second, writer, last}}
	j.scheduleLocked()
	if !first.started || !second.started || writer.started || last.started {
		t.Fatal("reader admission")
	}
	j.finishLocked("1", first)
	if writer.started || last.started {
		t.Fatal("writer bypass")
	}
	j.finishLocked("2", second)
	if !writer.started || last.started {
		t.Fatal("exclusive writer")
	}
	j.finishLocked("3", writer)
	if !last.started {
		t.Fatal("lost wakeup")
	}
}

func TestWorkerDisconnectKeepsIDAndLocalReceipts(t *testing.T) {
	p, _ := open(t)
	if err := p.jobs.prepare(); err != nil {
		t.Fatal(err)
	}
	if err := p.jobs.save("local", shellRecord{Session: "session", Result: shellResult{Status: "succeeded"}}); err != nil {
		t.Fatal(err)
	}
	var runs int
	p.worker = &shellWorker{scope: "scope", client: &http.Client{Transport: workerTransportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("X-CA-Workspace") != "scope" {
			t.Fatal("missing workspace scope")
		}
		switch r.URL.Path {
		case "/v1/shell":
			runs++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"running"`))}, nil
		case "/v1/operations/reset":
			var input map[string]string
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["session"] != "session" {
				t.Fatal("missing reset scope")
			}
			return &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader("busy"))}, nil
		default:
			return nil, io.ErrUnexpectedEOF
		}
	})}}
	reply, err := p.worker.execute(t.Context(), "session", "original", shellRequest{Command: "pwd"})
	if err != nil || !strings.Contains(reply.Output, `"operation_id":"original"`) || !strings.Contains(reply.Output, `"status":"outcome_unknown"`) || runs != 1 {
		t.Fatalf("uncertain command was replayed or lost: %s %v", reply.Output, err)
	}
	if err := p.ResetSessionShell(t.Context(), "session"); !errors.Is(err, ErrShellBusy) {
		t.Fatalf("unexpected reset %v", err)
	}
	jobs, err := p.Operations(t.Context(), "session")
	if err != nil || len(jobs) != 2 || jobs[0].ID != "local" || jobs[1].Status != "unavailable" {
		t.Fatalf("lost local jobs: %+v %v", jobs, err)
	}
}

func TestLiveShellPagesAndCancel(t *testing.T) {
	p, _ := open(t)
	j := &p.jobs
	if err := j.prepare(); err != nil {
		t.Fatal(err)
	}
	if err := j.save("original", shellRecord{Session: "session", Result: shellResult{Status: "running"}}); err != nil {
		t.Fatal(err)
	}
	job := &liveShellJob{session: "session", cancel: func() {}, input: func(string) error { t.Fatal("input after cancel"); return nil }}
	j.active = map[string]*liveShellJob{"original": job}
	defer delete(j.active, "original")
	text := strings.Repeat("a", 4095) + "跨页" + strings.Repeat("b", shellCapture) + "最后一行"
	_, _ = io.WriteString(job.writer(false), text)
	_, _ = io.WriteString(job.writer(true), "warning")
	if err := p.ResetSessionShell(t.Context(), "session"); !errors.Is(err, ErrShellBusy) {
		t.Fatalf("reset interrupted running shell: %v", err)
	}
	out, err := p.ShellOutputPage(t.Context(), "session", "original", 4095, 7)
	var view shellResult
	if err != nil || json.Unmarshal(out, &view) != nil || !strings.HasPrefix(view.Stdout, "跨页") || view.Stderr != "" || !view.Truncated || view.StdoutBytes != len(text) {
		t.Fatalf("bad cursor: %v bytes=%d truncated=%t", err, view.StdoutBytes, view.Truncated)
	}
	out, err = p.ShellOutputPage(t.Context(), "session", "original", shellCapture, 7)
	if err != nil || !strings.Contains(string(out), "最后一行") {
		t.Fatal("live capture lost the diagnostic tail")
	}
	if _, err = p.CancelOperation(t.Context(), "session", "workspace_shell", "original"); err != nil {
		t.Fatal(err)
	}
	if _, err = p.readShellOperation("session", shellRequest{OperationID: "original", Action: "input", Input: "no"}); err == nil {
		t.Fatal("input accepted after cancellation")
	}
	escaped := strings.Repeat("<", shellCapture)
	got, err := shellReply("original", ".", "read-only", shellResult{Status: "succeeded", Stdout: escaped, Stderr: escaped, StdoutTail: escaped, StderrTail: escaped}, 0)
	if err != nil || len(got.Output) > 32<<10 || !json.Valid([]byte(got.Output)) {
		t.Fatalf("receipt exceeds tool boundary: %d bytes", len(got.Output))
	}
}
