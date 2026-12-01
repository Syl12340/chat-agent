package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/sandbox"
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
	description := environmentDescription{
		ExecutionTarget:   p.executionTarget(),
		BrowserConfigured: p.web.BrowserEnabled(),
		OS:                runtime.GOOS,
		Arch:              runtime.GOARCH,
		Programs:          map[string]string{},
		Limits:            map[string]string{},
		WorkspaceRel:      ".",
		FileMode:          p.fileMode(),
		FileEditApproval:  !p.readOnly && !p.directEdits,
	}
	description.Workdir = p.shellCwd(probe.ToolSessionID(ctx))
	description.Available = sandboxReady()
	description.TaskCgroupConfigured = description.Available && shellJobsConfigured()
	description.Network = "unavailable: no confined shell is enabled here"
	description.Filesystem = "approved workspace via scoped file tools"
	if description.Available {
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
	for _, name := range probePrograms {
		var found string
		if description.Available {
			for _, dir := range strings.Split(shellPATH, ":") {
				candidate := filepath.Join(dir, name)
				if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
					found = candidate
					break
				}
			}
		}
		if found != "" {
			description.Programs[name] = found
		} else {
			description.Missing = append(description.Missing, name)
		}
	}
	sort.Strings(description.Missing)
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
	if p.worker != nil {
		var info workerInfo
		health, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		// Program discovery on the Core would describe the wrong executor.
		description.Programs, description.Missing = nil, nil
		description.Sandbox = sandbox.Status{}
		description.Limits = map[string]string{}
		description.Notes = nil
		description.Available = p.worker.call(health, "/v1/info", nil, &info) == nil
		description.TaskCgroupConfigured = description.Available
		description.Network = "worker unavailable; check the worker service"
		if description.Available {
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
			}
			if info.PersistentHome {
				description.Home = "persistent per conversation for workspace-write"
			}
			description.Limits["wait_seconds"] = "2 before returning the operation"
			description.Limits["execution_seconds"] = "900 by default, maximum 3600"
		}
	}
	return encoded(description)
}
