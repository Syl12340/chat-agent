package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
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
	shellExecutable = "/bin/sh"
	shellPATH       = "/usr/local/go/bin:/usr/bin:/bin:/usr/local/bin"
	shellCapture    = 64 << 10
	maxShellRecords = 128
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
	active map[string]context.CancelFunc
	wg     sync.WaitGroup
	closed bool
}

func (j *shellJobs) stop() {
	j.mu.Lock()
	j.closed = true
	for _, cancel := range j.active {
		cancel()
	}
	j.mu.Unlock()
	j.wg.Wait()
}

func (j *shellJobs) save(id string, record shellRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return storage.Replace(filepath.Join(j.dir, id+".json"), data)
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
	kept := 0
	for _, item := range items {
		id, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok || !storage.ValidID(id) || !item.Type().IsRegular() {
			continue
		}
		info, err := item.Info()
		if err == nil && time.Since(info.ModTime()) > 24*time.Hour && j.active[id] == nil {
			if os.Remove(filepath.Join(j.dir, item.Name())) == nil {
				continue
			}
		}
		kept++
	}
	if kept >= maxShellRecords {
		return errors.New("shell history quota reached; wait for completed records to expire")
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
	stdout, nextOut, moreOut := pageShellOutput(out.Stdout, offset)
	stderr, nextErr, moreErr := pageShellOutput(out.Stderr, offset)
	out.Stdout, out.Stderr = stdout, stderr
	if offset != 0 {
		out.StdoutTail, out.StderrTail = "", ""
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
	return p.readShellOperation(probe.ToolSessionID(ctx), args)
}

func (p *Plugin) readShellOperation(session string, args shellRequest) (pluginapi.Result, error) {
	id := args.OperationID
	if !storage.ValidID(id) || session == "" || args.Offset < 0 {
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
		cancel := j.active[id]
		if cancel == nil {
			record.Result.Status = "outcome_unknown"
		} else if args.Action == "cancel" {
			cancel()
			record.Result.Status = "cancel_requested"
		}
	}
	return shellReply(id, record.Cwd, record.Mode, record.Result, args.Offset)
}

func (p *Plugin) runShellJob(ctx context.Context, args shellRequest, cwd, dir, mode string) (pluginapi.Result, error) {
	if !sandboxReady() {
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
	timeout := 10 * time.Second
	if args.Background {
		timeout = 60 * time.Second
		if os.Getenv("CHAT_SHELL_CGROUP_ROOT") == "" {
			return shellReply("", cwd, mode, shellResult{Status: "SANDBOX_UNAVAILABLE", Detail: "background jobs need a task cgroup"}, 0)
		}
	}
	if args.TimeoutSeconds > 0 {
		timeout = time.Duration(args.TimeoutSeconds) * time.Second
	}
	parent := ctx
	if args.Background {
		parent = context.WithoutCancel(ctx)
	}
	runCtx, cancel := context.WithTimeout(parent, timeout)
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
		j.active = make(map[string]context.CancelFunc)
	}
	j.active[id] = cancel
	j.wg.Add(1)
	j.mu.Unlock()

	execute := func() shellResult {
		defer j.wg.Done()
		defer cancel()
		p.writeMu.Lock()
		out, err := runShell(runCtx, p.path, dir, args.Command, mode, "", args.Background, web)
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
		p.writeMu.Unlock()
		if err != nil {
			out.Detail = "executor could not start or apply its configured confinement"
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		delete(j.active, id)
		record.Updated, record.Result = time.Now().UTC(), out
		if err := j.save(id, record); err != nil {
			out.Status, out.Detail = "outcome_unknown", "could not persist the terminal result"
		}
		return out
	}
	if args.Background {
		go execute()
		return shellReply(id, cwd, mode, shellResult{Status: "running"}, 0)
	}
	return shellReply(id, cwd, mode, execute(), 0)
}
