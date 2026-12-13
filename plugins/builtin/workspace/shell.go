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
	outBase, errBase int
	Interactive      bool               `json:"interactive,omitempty"`
	Status           string             `json:"status"`
	Stdout           string             `json:"stdout,omitempty"`
	Stderr           string             `json:"stderr,omitempty"`
	StdoutTail       string             `json:"stdout_tail,omitempty"`
	StderrTail       string             `json:"stderr_tail,omitempty"`
	LogPath          string             `json:"log_path,omitempty"`
	StdoutBytes      int                `json:"stdout_bytes"`
	StderrBytes      int                `json:"stderr_bytes"`
	ExitCode         *int               `json:"exit_code,omitempty"`
	Truncated        bool               `json:"capture_truncated,omitempty"`
	ResourceScope    string             `json:"resource_scope,omitempty"`
	Network          string             `json:"network,omitempty"`
	NextCwd          string             `json:"next_cwd,omitempty"`
	PolicyDenied     *shellPolicyDenial `json:"policy_denied,omitempty"`
	Detail           string             `json:"detail,omitempty"`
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
	queue    []*liveShellJob
	mu       sync.Mutex
	dir      string
	active   map[string]*liveShellJob
	changing map[string]bool // starting or resetting the saved directory, by session
	wg       sync.WaitGroup
	closed   bool
}

type liveShellJob struct {
	ready           chan struct{}
	shared, started bool
	outLog, errLog  shellSpool
	cancel          context.CancelFunc
	session         string
	done            chan struct{}
	cancelRequested bool // guarded by shellJobs.mu
	mu              sync.Mutex
	stdout, stderr  cappedOutput
	input           func(string) error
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

// Keep counting and retaining the diagnostic tail after the prefix fills.
func (job *liveShellJob) writer(stderr bool) io.Writer {
	return shellOutputWriter(func(p []byte) (int, error) {
		job.mu.Lock()
		defer job.mu.Unlock()
		buf, log := &job.stdout, &job.outLog
		if stderr {
			buf, log = &job.stderr, &job.errLog
		}
		log.appendBytes(buf, p)
		buf.limit, buf.keepTail = shellCapture, true
		return buf.Write(p)
	})
}

type shellOutputWriter func([]byte) (int, error)

func (write shellOutputWriter) Write(p []byte) (int, error) { return write(p) }

func (job *liveShellJob) addOutput(out *shellResult) {
	job.mu.Lock()
	defer job.mu.Unlock()
	// Don't replace an incomplete final UTF-8 rune on a live read. The
	// settled receipt uses exactly the same conversion for completed data.
	out.Stdout = liveShellText(job.stdout.buf)
	out.Stderr = liveShellText(job.stderr.buf)
	out.StdoutBytes, out.StderrBytes = job.stdout.total, job.stderr.total
	if job.stdout.total > shellCapture {
		out.StdoutTail = liveShellText(job.stdout.tail)
		out.Truncated = true
	}
	if job.stderr.total > shellCapture {
		out.StderrTail = liveShellText(job.stderr.tail)
		out.Truncated = true
	}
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
				j.purgeLogs(id)
				continue
			}
		}
		kept = append(kept, receipt{id, info.ModTime(), info.Size()})
	}
	if len(kept) >= maxShellRecords {
		return errors.New("shell history quota reached; wait for completed records to expire")
	}
	sort.Slice(kept, func(i, k int) bool { return kept[i].modified.After(kept[k].modified) })
	for _, item := range kept[min(len(kept), shellLogRecords-1):min(len(kept), shellLogRecords+shellQueueLimit)] {
		if j.active[item.id] == nil {
			j.purgeLogs(item.id)
		}
	}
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
		record.Result.Detail = strings.TrimSpace(record.Result.Detail + " Captured output expired; only the receipt is retained.")
		if err := j.save(item.id, record); err != nil {
			return err
		}
		if err := os.Chtimes(path, item.modified, item.modified); err != nil {
			return err
		}
	}
	return nil
}

// The tool envelope is bounded after JSON escaping. Keep even binary or
// HTML-heavy output inside it so the ID and next offsets always survive.
func escapedShellSize(s string) int {
	data, _ := json.Marshal(s)
	return len(data)
}

func shellTail(tail string) string {
	if len(tail) > 4096 {
		tail = tail[len(tail)-4096:]
	}
	if escapedShellSize(tail) > 5<<10 {
		tail = tail[max(0, len(tail)-800):]
	}
	for len(tail) != 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}

func pageShellOutput(text string, offset int) (string, int, bool) {
	offset = min(max(offset, 0), len(text))
	for offset < len(text) && !utf8.RuneStart(text[offset]) {
		offset++
	}
	end := min(offset+4096, len(text))
	if len(text) > offset && escapedShellSize(text[offset:end]) > 9<<10 {
		end = min(offset+1536, len(text))
	}
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[offset:end], end, end < len(text)
}

func shellReply(id, cwd, mode string, out shellResult, offset int) (pluginapi.Result, error) {
	return shellReplyOffsets(id, cwd, mode, out, offset, offset)
}

func shellReplyOffsets(id, cwd, mode string, out shellResult, stdoutOffset, stderrOffset int) (pluginapi.Result, error) {
	stdout, nextOut, moreOut := pageShellOutput(out.Stdout, stdoutOffset-out.outBase)
	stderr, nextErr, moreErr := pageShellOutput(out.Stderr, stderrOffset-out.errBase)
	nextOut += out.outBase
	nextErr += out.errBase
	out.Stdout, out.Stderr = stdout, stderr
	if stdoutOffset != 0 && (moreOut || out.StdoutBytes <= shellCapture) {
		out.StdoutTail = ""
	}
	if stderrOffset != 0 && (moreErr || out.StderrBytes <= shellCapture) {
		out.StderrTail = ""
	}
	out.StdoutTail, out.StderrTail = shellTail(out.StdoutTail), shellTail(out.StderrTail)
	out.Network = shellNetwork(out)
	// The model may receive a prefix and a tail for spooled results. Keep
	// the operation handle and both page cursors ahead of untrusted output.
	data, err := json.Marshal(struct {
		OperationID string `json:"operation_id,omitempty"`
		Cwd         string `json:"cwd,omitempty"`
		Mode        string `json:"mode"`
		NextStdout  int    `json:"next_stdout_offset"`
		NextStderr  int    `json:"next_stderr_offset"`
		More        bool   `json:"more"`
		shellResult
	}{id, cwd, mode, nextOut, nextErr, moreOut || moreErr, out})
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
	session := probe.ToolSessionID(ctx)
	if args.Action != "status" || p.workerService {
		return p.shellOperation(ctx, session, args)
	}
	value, err := probe.AwaitReceipt(ctx, func(ctx context.Context) (string, error) {
		result, e := p.shellOperation(ctx, session, args)
		return result.Output, e
	})
	return pluginapi.Result{Output: value}, err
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
		if args.Action == "input" {
			return pluginapi.Result{}, errors.New("no interactive terminal in this conversation")
		}
		return shellReply(id, "", "", shellResult{Status: "outcome_unknown"}, 0)
	}
	if record.Result.Status == "running" || record.Result.Status == "queued" {
		job := j.active[id]
		if job == nil {
			if args.Action == "input" {
				return pluginapi.Result{}, errors.New("this terminal is no longer attached")
			}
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
				if job.cancelRequested {
					return pluginapi.Result{}, errors.New("terminal is stopping; no input sent")
				}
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
	j.pageLogs(id, &record.Result, stdoutOffset, stderrOffset)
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
	jobCtx, cancel := context.WithCancel(parent)
	job := &liveShellJob{cancel: cancel, session: session, done: make(chan struct{}), ready: make(chan struct{}), shared: p.isolated != nil && mode == "read-only" && !args.TTY}
	job.outLog.path = filepath.Join(j.dir, id+".stdout")
	job.errLog.path = filepath.Join(j.dir, id+".stderr")
	j.mu.Lock()
	if j.closed || len(j.active) >= shellQueueLimit || (!detachable && len(j.active) != 0) {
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
	initial := shellResult{Status: "running", Interactive: args.TTY}
	if len(j.queue) != 0 || !j.canDispatch(job) {
		initial.Status = "queued"
	}
	record := shellRecord{Session: session, Mode: mode, Cwd: cwd, Updated: time.Now().UTC(), Result: initial}
	if err := j.save(id, record); err != nil {
		j.mu.Unlock()
		cancel()
		return pluginapi.Result{}, err
	}
	if j.active == nil {
		j.active = make(map[string]*liveShellJob)
	}
	j.active[id] = job
	j.queue = append(j.queue, job)
	j.scheduleLocked()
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
			job.outLog.stop()
			job.errLog.stop()
			j.finishLocked(id, job)
			record.Updated, record.Result = time.Now().UTC(), out
			if err := j.save(id, record); err != nil {
				out.Status, out.Detail = "outcome_unknown", "could not persist the terminal result"
			}
		}()
		select {
		case <-jobCtx.Done():
			return shellResult{Status: "canceled"}
		case <-job.ready:
		}
		if jobCtx.Err() != nil {
			return shellResult{Status: "canceled"}
		}
		if !job.shared {
			p.writeMu.Lock()
			defer p.writeMu.Unlock()
		}
		if initial.Status == "queued" {
			if strings.TrimSpace(args.Cwd) == "" {
				cwd = p.shellCwd(session)
				dir = filepath.Join(p.path, filepath.FromSlash(cwd))
				record.Cwd = cwd
			}
			record.Result.Status = "running"
			record.Updated = time.Now().UTC()
			if err := j.save(id, record); err != nil {
				return shellResult{Status: "failed", Detail: "could not persist dispatch; command not started"}
			}
		}
		if jobCtx.Err() != nil {
			return shellResult{Status: "canceled"}
		}
		runCtx, stop := context.WithTimeout(jobCtx, timeout)
		defer stop()
		var err error
		if p.isolated != nil {
			out, err = p.isolated.run(runCtx, p.path, cwd, args.Command, mode, args.TTY, session, job)
		} else {
			out, err = runShell(runCtx, p.path, dir, args.Command, mode, "", detachable, web, job)
		}
		if mode == "workspace-write" && (out.StdoutTail != "" || out.StderrTail != "") {
			out.LogPath = p.saveShellLog(id, out)
		}
		if out.Status == "succeeded" && out.NextCwd != "" {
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
	initialCwd := cwd
	go func() { done <- execute() }()
	if (args.Background || initial.Status == "queued") && ctx.Err() == nil {
		return shellReply(id, initialCwd, mode, initial, 0)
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
