package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/sandbox"
	"chat-agent/internal/storage"
)

// The shell sandbox lets the model run arbitrary commands, which is only useful if it
// can find out what is there. Without this the model guesses at program names and
// spends steps rediscovering that `unzip` is missing. The answer is measured on every
// call rather than cached, because a cached capability list is exactly the kind of
// claim that goes stale after a deploy.
var probePrograms = []string{
	"bash", "sh", "dash", "go", "cargo", "rustc", "npm", "python3", "python", "node", "jq", "sed", "awk", "grep",
	"curl", "wget", "tar", "gzip", "unzip", "xz", "git", "make", "gcc", "file",
	"head", "tail", "sort", "uniq", "wc", "tr", "cut", "base64", "sha256sum",
}

// environmentDescription is what the model reads before deciding how to work.
type environmentDescription struct {
	ExecutionTarget      string            `json:"execution_target"`
	ExecutorState        string            `json:"executor_state"`
	BrowserConfigured    bool              `json:"browser_configured"`
	Available            bool              `json:"shell_available"`
	TaskCgroupConfigured bool              `json:"task_cgroup_configured"`
	OS                   string            `json:"os"`
	Arch                 string            `json:"arch"`
	Shell                string            `json:"shell"`
	Programs             map[string]string `json:"programs"`
	Missing              []string          `json:"missing_programs"`
	Workdir              string            `json:"workdir"`
	Home                 string            `json:"home"`
	TempDir              string            `json:"temp_dir"`
	Network              string            `json:"network"`
	WebBroker            string            `json:"web_broker,omitempty"`
	Filesystem           string            `json:"filesystem"`
	FileMode             string            `json:"file_mode"`
	FileEditApproval     bool              `json:"file_edit_approval"`
	Limits               map[string]string `json:"limits"`
	Sandbox              sandbox.Status    `json:"sandbox"`
	Worker               *workerInfo       `json:"worker,omitempty"`
	Notes                []string          `json:"notes"`
	WorkspaceRel         string            `json:"workspace"`
}

// environment answers "what can I actually run here". It reports what was found, not
// what is expected, so a missing tool shows up as missing instead of as a failure the
// model has to interpret from a shell error.
func (p *Plugin) environment(ctx context.Context, raw json.RawMessage) (pluginapi.Result, error) {
	return encoded(p.describeEnvironment(ctx, probe.ToolSessionID(ctx)))
}

// ExecutionStatus returns read-only, session-scoped executor facts to the app.
func (p *Plugin) ExecutionStatus(ctx context.Context, session string) (json.RawMessage, error) {
	if !storage.ValidID(session) {
		return nil, os.ErrInvalid
	}
	return json.Marshal(p.describeEnvironment(ctx, session))
}

func (p *Plugin) describeEnvironment(ctx context.Context, session string) environmentDescription {
	description := environmentDescription{
		ExecutionTarget:   p.executionTarget(),
		ExecutorState:     "unavailable",
		BrowserConfigured: p.web.BrowserEnabled(),
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		Programs:          map[string]string{},
		Limits:            map[string]string{},
		WorkspaceRel:      ".",
		FileMode:          p.fileMode(),
		FileEditApproval:  !p.readOnly && !p.directEdits,
	}
	description.Workdir = p.shellCwd(session)
	if p.worker != nil {
		p.describeWorker(ctx, session, &description)
		return description
	}
	description.Available = sandboxReady()
	description.TaskCgroupConfigured = description.Available && shellJobsConfigured()
	description.Network = "unavailable: no confined shell is enabled here"
	description.Filesystem = "approved workspace via scoped file tools"
	if description.Available {
		description.ExecutorState = "local_ready"
		description.Shell = developmentShell()
		description.Home = "private to each execution"
		description.TempDir = "private to each execution"
		description.Network = "sockets denied; use the host download tool"
		if p.shellWebEnabled() {
			description.WebBroker = `Set web_access=true to request one-operation approval. Run "$TMPDIR/ca-web" fetch URL or "$TMPDIR/ca-web" search QUERY. Replies are JSON. Up to 6 requests per operation. Run "$TMPDIR/ca-web" --help for the local contract (no network request).`
		}
		description.Filesystem = "approved workspace and runtime paths; workspace writes require workspace-write"
		if description.TaskCgroupConfigured {
			description.Limits["wait_seconds"] = "2 before returning the active operation"
			description.Limits["execution_seconds"] = "60 by default, up to 300"
		} else {
			description.Limits["execution_seconds"] = "up to 10, synchronous"
		}
		description.Limits["capture"] = "64 KiB per stream, paged"
		description.Limits["cgroup"] = "configuration is checked when starting the operation"
	}
	description.Programs, description.Missing = discoverShellPrograms(description.Available)
	description.Sandbox = sandbox.Probe()
	if description.Available {
		description.Notes = append(description.Notes, "each call starts a fresh process; successful shell commands preserve working directory per conversation. Workspace-write caches persist under .ca-cache. Persist environment settings in workspace scripts and use workspace_share for delivery")
		description.Notes = append(description.Notes, "programs were found on the runner PATH; start-up can still depend on sandbox policy or runtime dependencies")
	}
	if description.Sandbox.ABI == 0 && description.Sandbox.Reason != "" {
		description.Notes = append(description.Notes, "filesystem confinement is unavailable: "+description.Sandbox.Reason)
	}
	if len(description.Missing) > 0 {
		description.Notes = append(description.Notes, "programs in missing_programs are not available to the confined runner")
	}
	return description
}

func discoverShellPrograms(available bool) (map[string]string, []string) {
	programs := map[string]string{}
	var missing []string
	for _, name := range probePrograms {
		if available {
			for _, dir := range strings.Split(shellPATH, ":") {
				candidate := filepath.Join(dir, name)
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
					programs[name] = candidate
					break
				}
			}
		}
		if programs[name] == "" {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	return programs, missing
}

func (p *Plugin) describeWorker(ctx context.Context, session string, description *environmentDescription) {
	description.ExecutorState = "worker_unavailable"
	description.Workdir = ""
	description.Network = "worker unavailable; check the worker service"
	info, err := p.worker.info(ctx, session)
	if err != nil || info.Backend == "" || info.Shell == "" {
		return
	}
	description.Available = true
	description.ExecutorState = "worker_ready"
	description.TaskCgroupConfigured = true
	description.Workdir = info.Workdir
	description.Programs, description.Missing = info.Programs, info.Missing
	info.Workdir, info.Programs, info.Missing = "", nil, nil
	description.Worker = &info
	description.Shell = info.Shell
	if info.FileMode == "read-only" {
		description.FileMode = info.FileMode
	}
	description.Home = "private to each execution"
	description.TempDir = "private to each execution"
	description.Filesystem = "approved workspace and isolated runtime"
	description.Network = "no direct network"
	if info.Loopback {
		description.Network = "private loopback for this operation"
	}
	if info.PackageProxy {
		description.Network += "; standard HTTPS proxy for configured dependency hosts"
		description.Limits["package_hosts"] = strings.Join(info.PackageHosts, ", ")
	}
	if info.PersistentHome {
		description.Home = "/home/agent; persistent per conversation, read-only in read-only mode"
	}
	description.Limits["wait_seconds"] = strconv.Itoa(int(shellWait/time.Second)) + " before returning the operation"
	description.Limits["execution_seconds"] = strconv.Itoa(int(workerDefaultJobTime/time.Second)) + " by default, maximum " + strconv.Itoa(int(workerMaxJobTime/time.Second))
	if info.TaskMemoryBytes != 0 {
		description.Limits["task_memory_bytes"] = strconv.FormatUint(info.TaskMemoryBytes, 10)
	}
	if info.TaskPIDs != 0 {
		description.Limits["task_pids"] = strconv.FormatUint(info.TaskPIDs, 10)
	}
	if p.shellWebEnabled() {
		description.WebBroker = "For approved public HTTPS use workspace_download or web_access; brokered shell jobs run separately from the worker."
	}
	description.Notes = []string{"programs were found on the worker PATH; runtime dependencies and sandbox policy still apply", "each run has a fresh shell; the successful working directory is saved per conversation"}
	if info.PersistentHome {
		description.Notes = []string{
			"Use workspace_shell for arbitrary multi-step scripts (up to 32 KiB). Workspace and /home/agent persist; /tmp and processes are private to each operation. Working directory under /workspace survives normal exit, including command failure.",
			"Install Python dependencies in a workspace venv (python3 -m venv .venv; .venv/bin/pip install ...); npm install works in the project and npm -g uses ~/.local. Go caches and user caches persist in HOME.",
			"For environment variables or activation across operations, write ~/.config/chat-agent/env.sh; it is sourced by each shell. A shell export alone does not persist.",
			"Use background=true for long jobs, then status/input/cancel with the original operation_id. Local servers and clients must run within the same active operation. Never resubmit an operation merely because its response was interrupted.",
			"Save deliverables under /workspace and call workspace_share with their relative paths to return authenticated downloads. Host root and production credentials are not mounted; system packages require the operator, not sudo.",
		}
	}
}
