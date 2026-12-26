// Package localagent implements the Windows-side workspace endpoint.
//
// It is intentionally a workspace guard, not an operating-system sandbox.
// Files are resolved through os.Root and commands are selected from a fixed
// operator allow-list. The package never invokes a shell or privilege broker.
package localagent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"chat-agent/internal/execplane"
)

const Protocol = "ca.local-agent.v1"

// Kinds lists the task kinds the executor accepts. It is exported so the error a
// caller gets for an unknown kind can name the alternatives instead of only
// saying that something was unsupported.
var Kinds = []string{"list", "read", "search", "share", "write", "exec", "batch_inspect"}

type Task struct {
	Protocol    string `json:"protocol"`
	OperationID string `json:"operation_id"`
	// The host binds a task to the turn that authorized it. The endpoint does
	// not use these fields to broaden access; it echoes their inclusion through
	// RequestSHA256 so a receipt cannot be moved to another conversation.
	SessionID string `json:"session_id,omitempty"`
	RoleID    string `json:"role_id,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	// Kind is one of Kinds. "exec" runs the named entry of the operator's fixed
	// action allow-list; it is not a command line and takes no arguments.
	Kind    string `json:"kind"`
	Path    string `json:"path,omitempty"`
	Query   string `json:"query,omitempty"`
	Action  string `json:"action,omitempty"`
	Content string `json:"content,omitempty"`
	// ExpectedSHA256 is either the current lowercase SHA-256 or "missing".
	// Requiring it makes every write an explicit compare-and-swap operation.
	ExpectedSHA256 string                 `json:"expected_sha256,omitempty"`
	Artifacts      []string               `json:"artifacts,omitempty"`
	Inspection     []execplane.Inspection `json:"inspection,omitempty"`
}

type Artifact struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Bytes     int64  `json:"bytes"`
	SHA256    string `json:"sha256"`
}

func TaskDigest(task Task) string {
	raw, _ := json.Marshal(task)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

type Receipt struct {
	Protocol      string     `json:"protocol"`
	OperationID   string     `json:"operation_id"`
	RequestSHA256 string     `json:"request_sha256"`
	Status        string     `json:"status"`
	Output        string     `json:"output,omitempty"`
	Entries       []string   `json:"entries,omitempty"`
	Artifacts     []Artifact `json:"artifacts,omitempty"`
	// PendingArtifacts names the artifact digests the server has not received
	// yet. The command has finished; only attachment delivery is outstanding.
	PendingArtifacts []string       `json:"pending_artifacts,omitempty"`
	Error            string         `json:"error,omitempty"`
	StartedAt        time.Time      `json:"started_at"`
	CompletedAt      time.Time      `json:"completed_at"`
	Guard            map[string]any `json:"guard"`
}
