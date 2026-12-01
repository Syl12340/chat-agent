package localagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type Carrier struct {
	BaseURL string
	Device  string
	Token   string
	Client  *http.Client
	Actions []string

	streamMu sync.Mutex
	active   *streamJob
}

const ArtifactIdleTimeout = 60 * time.Second

var errArtifactIdle = errors.New("artifact upload stalled")

// artifactUploadReader updates the watchdog as the HTTP transport consumes
// request bytes. It also bounds idle time waiting for the server's response.
type artifactUploadReader struct {
	io.Reader
	mu       sync.Mutex
	lastRead time.Time
}

func (r *artifactUploadReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if n != 0 {
		r.mu.Lock()
		r.lastRead = time.Now()
		r.mu.Unlock()
	}
	return n, err
}

func (c *Carrier) Validate() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("local agent server must be an HTTPS origin")
	}
	// A loopback origin never crosses a network, so requiring TLS there only makes
	// local testing impossible. Anything else must be HTTPS.
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return errors.New("local agent server must be an HTTPS origin")
	}
	if c.Device == "" || c.Token == "" {
		return errors.New("local agent device and token are required")
	}
	c.BaseURL = strings.TrimRight(c.BaseURL, "/")
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 35 * time.Second}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (c *Carrier) Claim(ctx context.Context) (*Task, error) {
	request := map[string]any{"protocol": Protocol, "device_id": c.Device, "capabilities": c.capabilities(), "actions": c.Actions}
	var task Task
	status, err := c.call(ctx, http.MethodPost, "/api/local-agent/v1/tasks/claim", request, &task)
	if status == http.StatusNoContent {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &task, nil
}

func (c *Carrier) Complete(ctx context.Context, receipt Receipt) error {
	_, err := c.call(ctx, http.MethodPost, "/api/local-agent/v1/tasks/"+url.PathEscape(receipt.OperationID)+"/complete", map[string]any{"device_id": c.Device, "receipt": receipt}, nil)
	return err
}

func (c *Carrier) CancelRequested(ctx context.Context, operationID string) (bool, error) {
	var state struct {
		CancelRequested bool `json:"cancel_requested"`
	}
	_, err := c.call(ctx, http.MethodGet, "/api/local-agent/v1/tasks/"+url.PathEscape(operationID)+"/cancel", nil, &state)
	return state.CancelRequested, err
}

func (c *Carrier) UploadArtifact(ctx context.Context, operationID string, artifact Artifact, source io.Reader) error {
	return c.uploadArtifact(ctx, operationID, artifact, source, ArtifactIdleTimeout)
}

func (c *Carrier) uploadArtifact(ctx context.Context, operationID string, artifact Artifact, source io.Reader, idle time.Duration) error {
	ctx, cancel := context.WithCancelCause(ctx)
	body := &artifactUploadReader{Reader: io.LimitReader(source, artifactLimit+1), lastRead: time.Now()}
	var timer *time.Timer
	check := func() {
		body.mu.Lock()
		defer body.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if remaining := idle - time.Since(body.lastRead); remaining > 0 {
			timer.Reset(remaining)
		} else {
			cancel(errArtifactIdle)
		}
	}
	body.mu.Lock()
	timer = time.AfterFunc(idle, check)
	body.mu.Unlock()
	defer func() {
		cancel(nil)
		body.mu.Lock()
		timer.Stop()
		body.mu.Unlock()
	}()
	path := "/api/local-agent/v1/tasks/" + url.PathEscape(operationID) + "/artifacts/" + url.PathEscape(artifact.SHA256)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("X-Chat-Agent-ID", c.Device)
	req.Header.Set("Content-Type", artifact.MediaType)
	req.ContentLength = artifact.Bytes
	// Keep TLS, redirect policy and any injected transport. Only this transfer
	// uses progress and caller cancellation instead of the control timeout.
	client := *c.Client
	client.Timeout = 0
	response, err := client.Do(req)
	if err != nil {
		if errors.Is(context.Cause(ctx), errArtifactIdle) {
			return errArtifactIdle
		}
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return fmt.Errorf("artifact upload returned %s: %s", response.Status, strings.TrimSpace(string(message)))
	}
	return nil
}

func (c *Carrier) call(ctx context.Context, method, path string, input, output any) (int, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Chat-Agent-ID", c.Device)
	response, err := c.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNoContent {
		return response.StatusCode, nil
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		return response.StatusCode, fmt.Errorf("local agent carrier returned %s: %s", response.Status, strings.TrimSpace(string(message)))
	}
	if output != nil && json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(output) != nil {
		return response.StatusCode, errors.New("local agent carrier returned invalid JSON")
	}
	return response.StatusCode, nil
}
