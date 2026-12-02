package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/storage"
	"chat-agent/internal/webtools"
)

const (
	shellExecutable    = "/bin/sh"
	shellPATH          = "/usr/local/go/bin:/usr/bin:/bin:/usr/local/bin"
	shellCapture       = 64 << 10
	shellOutputRecords = 128
	maxShellRecords    = 8192
	shellWait          = 2 * time.Second
	shellShortLimit    = 10 * time.Second
	shellJobDefault    = 60 * time.Second
	shellJobLimit      = 300 * time.Second
)

type shellResult struct {
	Status        string             `json:"status"`
	Stdout        string             `json:"stdout,omitempty"`
	Stderr        string             `json:"stderr,omitempty"`
	StdoutTail    string             `json:"stdout_tail,omitempty"`
	StderrTail    string             `json:"stderr_tail,omitempty"`
	LogPath       string             `json:"log_path,omitempty"`
	StdoutBytes   int                `json:"stdout_bytes"`
	StderrBytes   int                `json:"stderr_bytes"`
	ExitCode      *int               `json:"exit_code,omitempty"`
	Truncated     bool               `json:"capture_truncated,omitempty"`
	ResourceScope string             `json:"resource_scope,omitempty"`
	Network       string             `json:"network,omitempty"`
	NextCwd       string             `json:"next_cwd,omitempty"`
	PolicyDenied  *shellPolicyDenial `json:"policy_denied,omitempty"`
	Detail        string             `json:"detail,omitempty"`
}

func unavailableShell() shellResult { return shellResult{Status: "SANDBOX_UNAVAILABLE"} }
func shellText(text string) string  { return strings.ToValidUTF8(text, "\uFFFD") }

type shellRequest struct {
	Workspace          string   `json:"workspace"`
	Action             string   `json:"action"`
	Command            string   `json:"command"`
	Cwd                string   `json:"cwd"`
	Mode               string   `json:"mode"`
	SandboxPermissions string   `json:"sandbox_permissions"`
	Justification      string   `json:"justification"`
	OperationID        string   `json:"operation_id"`
	TimeoutSeconds     int      `json:"timeout_seconds"`
	Background         bool     `json:"background"`
	AllowedDomains     []string `json:"allowed_domains,omitempty"`
	WebAccess          bool     `json:"web_access,omitempty"`
	Offset             int      `json:"offset"`
	StdoutOffset       *int     `json:"stdout_offset,omitempty"`
	StderrOffset       *int     `json:"stderr_offset,omitempty"`
	TTY                bool     `json:"tty,omitempty"`
	Input              string   `json:"input,omitempty"`
}

type shellWebAccess struct {
	client  *webtools.Client
	session string
	domains []string
	dir     string
}

func (p *Plugin) shellWebEnabled() bool {
	if !p.web.FetchEnabled() {
		return false
	}
	python, err := os.Stat("/usr/bin/python3")
	return err == nil && python.Mode().IsRegular() && python.Mode().Perm()&0111 != 0
}

type shellRecord struct {
	Session string      `json:"session"`
	Mode    string      `json:"mode"`
	Cwd     string      `json:"cwd,omitempty"`
	Updated time.Time   `json:"updated"`
	Result  shellResult `json:"result"`
}

type shellJobs struct {
	mu     sync.Mutex
	dir    string
	active map[string]*liveShellJob
	wg     sync.WaitGroup
	closed bool
}

type liveShellJob struct {
	cancel          context.CancelFunc
	session         string
	done            chan struct{}
	cancelRequested bool // guarded by shellJobs.mu
	mu              sync.Mutex
	stdout, stderr  []byte
	input           func(string) error
}

// Keep a bounded prefix for polling. The executor also retains the final
// diagnostic tail in its settled receipt.
func (job *liveShellJob) writer(stderr bool) io.Writer {
	return shellOutputWriter(func(p []byte) (int, error) {
		job.mu.Lock()
		defer job.mu.Unlock()
		buf := &job.stdout
		if stderr {
			buf = &job.stderr
		}
		*buf = append(*buf, p[:min(len(p), shellCapture-len(*buf))]...)
		return len(p), nil
	})
}

type shellOutputWriter func([]byte) (int, error)

func (write shellOutputWriter) Write(p []byte) (int, error) { return write(p) }

func (job *liveShellJob) addOutput(out *shellResult) {
	job.mu.Lock()
	defer job.mu.Unlock()
	// Don't replace an incomplete final UTF-8 rune on a live read. The
	// settled receipt uses exactly the same conversion for completed data.
	out.Stdout = liveShellText(job.stdout)
	out.Stderr = liveShellText(job.stderr)
	out.StdoutBytes, out.StderrBytes = len(job.stdout), len(job.stderr)
}

func liveShellText(b []byte) string {
	for i := len(b) - 1; i >= max(0, len(b)-utf8.UTFMax) && i >= 0; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				b = b[:i]
			}
			break
		}
	}
	return shellText(string(b))
}

func (j *shellJobs) stop() {
	j.mu.Lock()
	j.closed = true
	for _, job := range j.active {
		job.cancel()
	}
	j.mu.Unlock()
	j.wg.Wait()
}

func (j *shellJobs) save(id string, record shellRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return storage.ReplaceDurable(filepath.Join(j.dir, id+".json"), data)
}

func (j *shellJobs) read(id string) (shellRecord, error) {
	var record shellRecord
	data, err := os.ReadFile(filepath.Join(j.dir, id+".json"))
	if err == nil {
		err = json.Unmarshal(data, &record)
	}
	return record, err
}

func (j *shellJobs) prepare() error {
	if err := os.MkdirAll(j.dir, 0700); err != nil {
		return err
	}
	items, err := os.ReadDir(j.dir)
	if err != nil {
		return err
	}
	type receipt struct {
		id       string
		modified time.Time
		size     int64
	}
	var kept []receipt
	for _, item := range items {
		id, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok || !storage.ValidID(id) || !item.Type().IsRegular() {
			continue
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		if time.Since(info.ModTime()) > 7*24*time.Hour && j.active[id] == nil {
			if os.Remove(filepath.Join(j.dir, item.Name())) == nil {
				continue
			}
		}
		kept = append(kept, receipt{id, info.ModTime(), info.Size()})
	}
	if len(kept) >= maxShellRecords {
		return errors.New("shell history quota reached; wait for completed records to expire")
	}
	sort.Slice(kept, func(i, k int) bool { return kept[i].modified.After(kept[k].modified) })
	for _, item := range kept[min(len(kept), shellOutputRecords-1):] {
		if j.active[item.id] != nil || item.size <= 1024 {
			continue
		}
		path := filepath.Join(j.dir, item.id+".json")
		record, err := j.read(item.id)
		if err != nil || record.Result.Status == "running" ||
			record.Result.Stdout == "" && record.Result.Stderr == "" && record.Result.StdoutTail == "" && record.Result.StderrTail == "" {
			continue
		}
		record.Result.Stdout, record.Result.Stderr, record.Result.StdoutTail, record.Result.StderrTail = "", "", "", ""
		record.Result.Truncated = true
		if err := j.save(item.id, record); err != nil {
			return err
		}
		if err := os.Chtimes(path, item.modified, item.modified); err != nil {
			return err
		}
	}
	return nil
}

func pageShellOutput(text string, offset int) (string, int, bool) {
	offset = min(max(offset, 0), len(text))
	for offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	end := min(offset+4096, len(text))
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[offset:end], end, end < len(text)
}

func shellReply(id, cwd, mode string, out shellResult, offset int) (pluginapi.Result, error) {
	return shellReplyOffsets(id, cwd, mode, out, offset, offset)
}

func shellReplyOffsets(id, cwd, mode string, out shellResult, stdoutOffset, stderrOffset int) (pluginapi.Result, error) {
	stdout, nextOut, moreOut := pageShellOutput(out.Stdout, stdoutOffset)
	stderr, nextErr, moreErr := pageShellOutput(out.Stderr, stderrOffset)
	out.Stdout, out.Stderr = stdout, stderr
	if stdoutOffset != 0 {
		out.StdoutTail = ""
	}
	if stderrOffset != 0 {
		out.StderrTail = ""
	}
	out.Network = shellNetwork(out)
	data, err := json.Marshal(struct {
		shellResult
		OperationID string `json:"operation_id,omitempty"`
		Cwd         string `json:"cwd,omitempty"`
		Mode        string `json:"mode"`
		NextStdout  int    `json:"next_stdout_offset"`
		NextStderr  int    `json:"next_stderr_offset"`
		More        bool   `json:"more"`
	}{out, id, cwd, mode, nextOut, nextErr, moreOut || moreErr})
	return pluginapi.Result{Output: string(data)}, err
}

func shellNetwork(out shellResult) string {
	if out.ResourceScope == "" || out.Status == "SANDBOX_UNAVAILABLE" {
		return ""
	}
	if out.Network != "" {
		return out.Network
	}
	return "none"
}

func (p *Plugin) shellStatus(ctx context.Context, args shellRequest) (pluginapi.Result, error) {
	return p.shellOperation(ctx, probe.ToolSessionID(ctx), args)
}

func (p *Plugin) shellOperation(ctx context.Context, session string, args shellRequest) (pluginapi.Result, error) {
	if !storage.ValidID(args.OperationID) || !storage.ValidID(session) {
		return pluginapi.Result{}, errors.New("invalid operation scope")
	}
	// Older receipts and approved web-broker commands belong to the Core.
	if p.worker != nil {
		if record, err := p.jobs.read(args.OperationID); err != nil || record.Session != session {
			return p.worker.execute(ctx, session, "", args)
		}
	}
	return p.readShellOperation(session, args)
}

func (p *Plugin) readShellOperation(session string, args shellRequest) (pluginapi.Result, error) {
	id := args.OperationID
	stdoutOffset, stderrOffset := args.Offset, args.Offset
	if args.StdoutOffset != nil {
		stdoutOffset = *args.StdoutOffset
	}
	if args.StderrOffset != nil {
		stderrOffset = *args.StderrOffset
	}
	if !storage.ValidID(id) || session == "" || min(stdoutOffset, stderrOffset) < 0 {
		return pluginapi.Result{}, errors.New("status or cancel requires a valid operation_id in this conversation")
	}
	j := &p.jobs
	j.mu.Lock()
	defer j.mu.Unlock()
	record, err := j.read(id)
	if err != nil || record.Session != session {
		return shellReply(id, "", "", shellResult{Status: "outcome_unknown"}, 0)
	}
	if record.Result.Status == "running" {
		job := j.active[id]
		if job == nil {
			record.Result.Status = "outcome_unknown"
		} else {
			job.addOutput(&record.Result)
			if args.Action == "cancel" {
				job.cancelRequested = true
				job.cancel()
			}
			if job.cancelRequested {
				record.Result.Status = "cancel_requested"
			}
			if args.Action == "input" {
				job.mu.Lock()
				input := job.input
				job.mu.Unlock()
				if input == nil {
					return pluginapi.Result{}, errors.New("this operation has no ready interactive terminal")
				}
				if err := input(args.Input); err != nil {
					return pluginapi.Result{}, err
				}
			}
		}
	} else if args.Action == "input" {
		return pluginapi.Result{}, errors.New("this operation has already ended")
	}
	return shellReplyOffsets(id, record.Cwd, record.Mode, record.Result, stdoutOffset, stderrOffset)
}

func (p *Plugin) runShellJob(ctx context.Context, args shellRequest, cwd, dir, mode string) (pluginapi.Result, error) {
	if !p.shellAvailable() {
		return shellReply("", cwd, mode, unavailableShell(), 0)
	}
	j := &p.jobs
	id, session := probe.ToolOperationID(ctx), probe.ToolSessionID(ctx)
	if !storage.ValidID(id) || !storage.ValidID(session) {
		return pluginapi.Result{}, errors.New("shell requires a recorded conversation operation")
	}
	var web *shellWebAccess
	if args.WebAccess || len(args.AllowedDomains) != 0 {
		if !p.shellWebEnabled() {
			return pluginapi.Result{}, errors.New("WEB_BROKER_UNAVAILABLE: needs the configured web client and /usr/bin/python3")
		}
		web = &shellWebAccess{client: p.web, session: session, domains: args.AllowedDomains}
	}
	detachable := shellJobsConfigured()
	if !detachable && (args.Background || args.TimeoutSeconds > int(shellShortLimit/time.Second)) {
		return shellReply("", cwd, mode, shellResult{Status: "SANDBOX_UNAVAILABLE", Detail: "long operations need a working task cgroup"}, 0)
	}
	timeout := shellShortLimit
	if args.TimeoutSeconds > 0 {
		timeout = time.Duration(args.TimeoutSeconds) * time.Second
	} else if detachable {
		timeout = shellJobDefault
		if p.workerService {
			timeout = workerDefaultJobTime
		}
	}
	if err := ctx.Err(); err != nil {
		return pluginapi.Result{}, err
	}
	parent := ctx
	if detachable {
		parent = context.WithoutCancel(ctx)
	}
	runCtx, cancel := context.WithTimeout(parent, timeout)
	job := &liveShellJob{cancel: cancel, session: session, done: make(chan struct{})}
	j.mu.Lock()
	if j.closed || len(j.active) != 0 {
		j.mu.Unlock()
		cancel()
		return pluginapi.Result{}, errors.New("shell is busy or stopping; query the existing operation")
	}
	if _, err := os.Stat(filepath.Join(j.dir, id+".json")); !errors.Is(err, os.ErrNotExist) {
		j.mu.Unlock()
		cancel()
		return pluginapi.Result{}, errors.New("operation already exists or could not be checked; query its status")
	}
	if err := j.prepare(); err != nil {
		j.mu.Unlock()
		cancel()
		return pluginapi.Result{}, err
	}
	record := shellRecord{Session: session, Mode: mode, Cwd: cwd, Updated: time.Now().UTC(), Result: shellResult{Status: "running"}}
	if err := j.save(id, record); err != nil {
		j.mu.Unlock()
		cancel()
		return pluginapi.Result{}, err
	}
	if j.active == nil {
		j.active = make(map[string]*liveShellJob)
	}
	j.active[id] = job
	j.wg.Add(1)
	j.mu.Unlock()

	execute := func() (out shellResult) {
		defer j.wg.Done()
		defer close(job.done)
		defer cancel()
		defer func() {
			if recover() != nil {
				out = shellResult{Status: "outcome_unknown", Detail: "executor stopped unexpectedly; inspect saved state before retrying"}
			}
			j.mu.Lock()
			defer j.mu.Unlock()
			delete(j.active, id)
			record.Updated, record.Result = time.Now().UTC(), out
			if err := j.save(id, record); err != nil {
				out.Status, out.Detail = "outcome_unknown", "could not persist the terminal result"
			}
		}()
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		var err error
		if p.isolated != nil {
			out, err = p.isolated.run(runCtx, p.path, cwd, args.Command, mode, args.TTY, session, job)
		} else {
			out, err = runShell(runCtx, p.path, dir, args.Command, mode, "", detachable, web, job)
		}
		if mode == "workspace-write" && (out.StdoutTail != "" || out.StderrTail != "") {
			out.LogPath = p.saveShellLog(id, out)
		}
		if out.NextCwd != "" {
			if info, statErr := p.root.Stat(out.NextCwd); statErr == nil && info.IsDir() {
				if saveErr := p.saveShellCwd(session, out.NextCwd); saveErr != nil {
					out.Detail = "command finished, but the next working directory could not be saved"
					out.NextCwd = ""
				}
			} else {
				out.NextCwd = ""
			}
		}
		if err != nil {
			out.Detail = "executor could not start or apply its configured confinement"
		}
		return out
	}
	if !detachable {
		return shellReply(id, cwd, mode, execute(), 0)
	}
	done := make(chan shellResult, 1)
	go func() { done <- execute() }()
	if args.Background && ctx.Err() == nil {
		return shellReply(id, cwd, mode, shellResult{Status: "running"}, 0)
	}
	timer := time.NewTimer(shellWait)
	defer timer.Stop()
	select {
	case out := <-done:
		return shellReply(id, cwd, mode, out, 0)
	case <-timer.C:
		if ctx.Err() == nil {
			return p.readShellOperation(session, shellRequest{OperationID: id})
		}
	case <-ctx.Done():
	}
	// The caller still owned the operation when it canceled the wait.
	cancel()
	return pluginapi.Result{}, ctx.Err()
}

func shellJobsConfigured() bool { return os.Getenv("CHAT_SHELL_CGROUP_ROOT") != "" }
