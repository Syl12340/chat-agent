package localagent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/execplane"
	"chat-agent/internal/storage"
)

type Executor struct {
	Guard   *Guard
	Actions map[string][]string
	Store   *ReceiptStore
	Timeout time.Duration
	mu      sync.Mutex
}

func (e *Executor) Execute(parent context.Context, task Task) Receipt {
	return e.execute(parent, task, "", nil)
}

func (e *Executor) execute(parent context.Context, task Task, delivery string, emit func(string, string)) Receipt {
	e.mu.Lock()
	defer e.mu.Unlock()
	started := time.Now().UTC()
	receipt := Receipt{Protocol: Protocol, OperationID: task.OperationID, StartedAt: started,
		Guard: map[string]any{"kind": "workspace-guard", "workspace": e.Guard.Path(), "os_sandbox": false, "shell": false, "privilege_escalation": false}}
	receipt.RequestSHA256 = TaskDigest(task)
	if prior, ok := e.Store.Get(task.OperationID); ok {
		if prior.RequestSHA256 == receipt.RequestSHA256 {
			if prior.Status == "in_progress" {
				prior.Status, prior.Error, prior.CompletedAt = "failed", "previous execution did not record an outcome; verify it before retrying", time.Now().UTC()
				_ = e.Store.put(prior, delivery)
			} else if delivery != "" {
				_ = e.Store.put(prior, delivery)
			}
			return prior
		}
		receipt.Status, receipt.Error, receipt.CompletedAt = "rejected", "operation identity was already used for a different task", time.Now().UTC()
		return receipt
	}
	if task.Kind == "write" || task.Kind == "exec" {
		started := receipt
		started.Status = "in_progress"
		if err := e.Store.Put(started); err != nil {
			receipt.Status, receipt.Error, receipt.CompletedAt = "failed", "could not durably register the operation before execution", time.Now().UTC()
			return receipt
		}
	}
	if task.Protocol != Protocol || !storage.ValidID(task.OperationID) || !strings.HasPrefix(task.OperationID, "op_") {
		receipt.Status, receipt.Error, receipt.CompletedAt = "rejected", "invalid task protocol or operation identity", time.Now().UTC()
		return receipt
	}
	if parent.Err() != nil {
		receipt.Status, receipt.Error, receipt.CompletedAt = "canceled", "canceled before execution", time.Now().UTC()
		_ = e.Store.put(receipt, delivery)
		return receipt
	}
	ctx, cancel := context.WithTimeout(parent, e.timeout())
	defer cancel()
	var err error
	switch task.Kind {
	case "list":
		receipt.Entries, err = e.Guard.List(task.Path)
	case "read":
		var text string
		if text, err = e.Guard.Read(task.Path); err == nil {
			// Guard.Write verifies the digest of what Guard.Read returned, so the
			// caller needs it in the same result: without it there is no way to ever
			// satisfy the precondition and edits of existing files stall here too.
			digest := sha256.Sum256([]byte(text))
			receipt.Output = fmt.Sprintf("%s\n\n---\nsha256: %x\nbytes: %d", text, digest, len(text))
		}
	case "search":
		receipt.Entries, err = e.Guard.Search(task.Query)
	case "batch_inspect":
		if len(task.Artifacts) != 0 {
			err = errors.New("batch_inspect cannot publish artifacts")
			break
		}
		var results []execplane.InspectionResult
		results, err = execplane.Inspect(ctx, e.Guard, task.Inspection)
		if err == nil {
			data, marshalErr := json.Marshal(results)
			receipt.Output, err = string(data), marshalErr
		}
	case "share":
		if len(task.Artifacts) == 0 {
			err = errors.New("share requires at least one artifact")
		}
	case "write":
		err = e.Guard.Write(task.Path, task.Content, task.ExpectedSHA256, task.OperationID)
		if err == nil {
			receipt.Output = "workspace file replaced"
		}
	case "exec":
		receipt.Output, err = e.runActionStream(ctx, task.Action, task.OperationID, emit)
	default:
		// Name the accepted kinds: a caller that guessed "action" for the fixed
		// allow-list has no way to discover "exec" from a bare refusal.
		err = fmt.Errorf("unsupported local agent task kind %q; expected one of %s", task.Kind, strings.Join(Kinds, ", "))
	}
	if err == nil && len(task.Artifacts) > 16 {
		err = errors.New("a task may publish at most 16 artifacts")
	}
	if err == nil {
		for _, path := range task.Artifacts {
			artifact, artifactErr := e.Guard.Artifact(path)
			if artifactErr != nil {
				err = artifactErr
				break
			}
			receipt.Artifacts = append(receipt.Artifacts, artifact)
		}
	}
	receipt.CompletedAt = time.Now().UTC()
	if parent.Err() != nil || ctx.Err() == context.Canceled {
		receipt.Status, receipt.Error = "canceled", "execution endpoint confirmed cancellation"
	} else if err != nil {
		receipt.Status, receipt.Error = "failed", err.Error()
	} else {
		receipt.Status = "completed"
	}
	if err := e.Store.put(receipt, delivery); err != nil {
		receipt.Status, receipt.Error = "failed", "execution outcome could not be recorded; verify before retrying"
		receipt.Artifacts = nil
	}
	return receipt
}

func (e *Executor) timeout() time.Duration {
	if e.Timeout <= 0 || e.Timeout > 5*time.Minute {
		return 2 * time.Minute
	}
	return e.Timeout
}

func (e *Executor) runAction(ctx context.Context, name, operationID string) (string, error) {
	return e.runActionStream(ctx, name, operationID, nil)
}

func (e *Executor) runActionStream(ctx context.Context, name, operationID string, emit func(string, string)) (string, error) {
	argv := e.Actions[name]
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return "", errors.New("action is not in the local allow-list")
	}
	// The operation id travels in the environment (CHAT_OPERATION_ID), not on the
	// command line. Appending it as an argument made every ordinary program reject
	// the call: `go version --operation-id op_x` fails with an unknown flag, so no
	// allow-listed action could run at all.
	args := append([]string(nil), argv[1:]...)
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.Dir = e.Guard.Path()
	cmd.Env = processEnvironment(operationID)
	cmd.WaitDelay = time.Second
	var stdout, stderr cappedBuffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if emit != nil {
		cmd.Stdout = actionStream{buffer: &stdout, stream: "stdout", emit: emit}
		cmd.Stderr = actionStream{buffer: &stderr, stream: "stderr", emit: emit}
	}
	configureActionCancellation(cmd)
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return stdout.String(), errors.New(detail)
	}
	return stdout.String(), nil
}

type actionStream struct {
	buffer *cappedBuffer
	stream string
	emit   func(string, string)
}

func (s actionStream) Write(p []byte) (int, error) {
	remaining := max(0, (32<<10)-s.buffer.Len())
	for current := p[:min(remaining, len(p))]; len(current) != 0; {
		next := min(2048, len(current))
		s.emit(s.stream, string(current[:next]))
		current = current[next:]
	}
	return s.buffer.Write(p)
}

func processEnvironment(operationID string) []string {
	env := []string{"CHAT_LOCAL_AGENT=1", "CHAT_OPERATION_ID=" + operationID}
	if runtime.GOOS == "windows" {
		for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP", "PATH"} {
			if value := os.Getenv(key); value != "" {
				env = append(env, key+"="+value)
			}
		}
		return env
	}
	return append(env, "PATH=/usr/bin:/bin", "LANG=C")
}

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(p []byte) (int, error) {
	const limit = 256 << 10
	written := len(p)
	if b.Len() < limit {
		remaining := limit - b.Len()
		if len(p) > remaining {
			p = p[:remaining]
		}
		_, _ = b.Buffer.Write(p)
	}
	return written, nil
}
