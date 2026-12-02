package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"chat-agent/internal/pluginapi"
)

const WorkerMarker = "__shell-worker"
const NamespaceEntryMarker = "__shell-namespace-entry"
const workerControlTimeout = 12 * time.Second
const (
	workerDefaultJobTime = 15 * time.Minute
	workerMaxJobTime     = time.Hour
)

func workerRequestTimeout(path string, body any) time.Duration {
	if call, ok := body.(workerCall); path == "/v1/shell" && ok && (call.Args.Action == "" || call.Args.Action == "run") {
		return workerMaxJobTime + workerControlTimeout
	}
	return workerControlTimeout
}

type shellWorker struct {
	client *http.Client
	scope  string
}

type workerCall struct {
	Session string       `json:"session"`
	ID      string       `json:"id,omitempty"`
	Scope   string       `json:"scope"`
	Args    shellRequest `json:"args"`
}

func (p *Plugin) workerScope() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.path)))
}

type workerInfo struct {
	Disk            *shellDiskStatus  `json:"disk,omitempty"`
	Backend         string            `json:"backend"`
	Shell           string            `json:"shell"`
	FileMode        string            `json:"file_mode"`
	PersistentHome  bool              `json:"persistent_home"`
	Loopback        bool              `json:"loopback"`
	PTY             bool              `json:"pty"`
	PackageProxy    bool              `json:"package_proxy"`
	PackageHosts    []string          `json:"package_hosts,omitempty"`
	TaskMemoryBytes uint64            `json:"task_memory_bytes,omitempty"`
	TaskPIDs        uint64            `json:"task_pids,omitempty"`
	Workdir         string            `json:"workdir,omitempty"`
	Programs        map[string]string `json:"programs,omitempty"`
	Missing         []string          `json:"missing_programs,omitempty"`
}

type shellDiskStatus struct {
	TotalBytes uint64 `json:"total_bytes"`
	FreeBytes  uint64 `json:"free_bytes"`
	FreeInodes uint64 `json:"free_inodes"`
}

func (w *shellWorker) info(ctx context.Context, session string) (workerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var info workerInfo
	path := "/v1/info"
	if session != "" {
		path += "?session=" + url.QueryEscape(session)
	}
	err := w.call(ctx, path, nil, &info)
	return info, err
}

type isolatedShell struct {
	info  workerInfo
	state string
	hosts []string
}

func (p *Plugin) ConfigureWorker(socket string) error {
	if socket == "" {
		return nil
	}
	if !filepath.IsAbs(socket) || filepath.Clean(socket) != socket {
		return errors.New("shell worker socket must be an absolute clean path")
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", socket)
		},
		MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second,
	}
	p.worker = &shellWorker{client: &http.Client{Transport: transport}, scope: p.workerScope()}
	return nil
}

func (w *shellWorker) call(ctx context.Context, path string, body any, output any) error {
	ctx, cancel := context.WithTimeout(ctx, workerRequestTimeout(path, body))
	defer cancel()
	var payload []byte
	method := http.MethodGet
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return err
		}
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://shell-worker"+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("X-CA-Workspace", w.scope)
	response, err := w.client.Do(req)
	if err != nil {
		return errors.New("shell worker did not respond; query the original operation before retrying")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 2048))
		return errors.New(string(message))
	}
	return json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(output)
}

func (w *shellWorker) execute(ctx context.Context, session, id string, args shellRequest) (pluginapi.Result, error) {
	var output json.RawMessage
	err := w.call(ctx, "/v1/shell", workerCall{Session: session, ID: id, Scope: w.scope, Args: args}, &output)
	return pluginapi.Result{Output: string(output)}, err
}
