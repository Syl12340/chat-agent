package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sort"
	"strings"
	"time"

	"chat-agent/internal/storage"
	"chat-agent/internal/webscript"
)

// OperationStatus reads an existing receipt in the authenticated conversation.
// It does not dispatch a tool call or change the execution state.
func (p *Plugin) OperationStatus(ctx context.Context, session, kind, id string) (json.RawMessage, error) {
	return p.operationControl(ctx, session, kind, id, false)
}

func (p *Plugin) CancelOperation(ctx context.Context, session, kind, id string) (json.RawMessage, error) {
	return p.operationControl(ctx, session, kind, id, true)
}

func (p *Plugin) operationControl(ctx context.Context, session, kind, id string, cancel bool) (json.RawMessage, error) {
	if !storage.ValidID(id) || session == "" {
		return nil, errors.New("invalid operation scope")
	}
	switch kind {
	case "workspace_shell":
		action := "status"
		if cancel {
			action = "cancel"
		}
		result, err := p.shellOperation(ctx, session, shellRequest{Workspace: "server", OperationID: id, Action: action})
		return json.RawMessage(result.Output), err
	case "web_script":
		env := webscript.Environment{Runtime: p.webRuntime, Session: session, ExecutionTarget: p.executionTarget()}
		action := webscript.ActionStatus
		if cancel {
			action = webscript.ActionCancel
		}
		result, err := env.Run(ctx, webscript.Request{Action: action, OperationID: id})
		if err != nil {
			return nil, err
		}
		if result.Failure != nil && result.Failure.Code == webscript.CodeOperationUnknown {
			return json.RawMessage(`{"status":"outcome_unknown"}`), nil
		}
		output, err := result.Output(16 << 10)
		return json.RawMessage(output), err
	default:
		return nil, errors.New("unsupported operation kind")
	}
}

type OperationSummary struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Status  string    `json:"status"`
	Updated time.Time `json:"updated"`
}

func (j *shellJobs) list(session string) ([]OperationSummary, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	items, err := os.ReadDir(j.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var out []OperationSummary
	for _, item := range items {
		id, ok := strings.CutSuffix(item.Name(), ".json")
		if !ok || !storage.ValidID(id) || !item.Type().IsRegular() {
			continue
		}
		record, err := j.read(id)
		if err != nil || record.Session != session {
			continue
		}
		status := record.Result.Status
		if status == "running" {
			if job := j.active[id]; job == nil {
				status = "outcome_unknown"
			} else if job.cancelRequested {
				status = "cancel_requested"
			}
		}
		out = append(out, OperationSummary{id, "workspace_shell", status, record.Updated})
	}
	sort.Slice(out, func(i, k int) bool {
		active := func(status string) bool { return status == "running" || status == "cancel_requested" }
		if active(out[i].Status) != active(out[k].Status) {
			return active(out[i].Status)
		}
		return out[i].Updated.After(out[k].Updated)
	})
	return out[:min(12, len(out))], nil
}

func (p *Plugin) Operations(ctx context.Context, session string) ([]OperationSummary, error) {
	items, err := p.jobs.list(session)
	if err != nil {
		return nil, err
	}
	if p.worker != nil {
		var external []OperationSummary
		if err := p.worker.call(ctx, "/v1/operations?session="+session, nil, &external); err != nil {
			return nil, err
		}
		items = append(items, external...)
	}
	for _, op := range p.webRuntime.SessionOperations(session) {
		items = append(items, OperationSummary{op.ID, "web_script", op.Status, op.Updated})
	}
	return items, nil
}

func (j *shellJobs) stopSession(ctx context.Context, session string) error {
	j.mu.Lock()
	var done <-chan struct{}
	for _, job := range j.active {
		if job.session == session {
			job.cancelRequested = true
			job.cancel()
			done = job.done
		}
	}
	j.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (p *Plugin) StopSessionOperations(ctx context.Context, session string) error {
	if !storage.ValidID(session) {
		return os.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := p.jobs.stopSession(ctx, session); err != nil {
		return err
	}
	if err := p.webRuntime.StopSession(ctx, session); err != nil {
		return err
	}
	if p.worker == nil {
		return nil
	}
	var result struct{}
	return p.worker.call(ctx, "/v1/operations/stop", struct {
		Session string `json:"session"`
	}{session}, &result)
}
