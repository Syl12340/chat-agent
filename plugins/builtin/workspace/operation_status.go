package workspace

import (
	"context"
	"encoding/json"
	"errors"

	"chat-agent/internal/storage"
	"chat-agent/internal/webscript"
)

// OperationStatus reads an existing receipt in the authenticated conversation.
// It does not dispatch a tool call or change the execution state.
func (p *Plugin) OperationStatus(ctx context.Context, session, kind, id string) (json.RawMessage, error) {
	if !storage.ValidID(id) || session == "" {
		return nil, errors.New("invalid operation scope")
	}
	switch kind {
	case "workspace_shell":
		result, err := p.shellOperation(ctx, session, shellRequest{Workspace: "server", OperationID: id, Action: "status"})
		return json.RawMessage(result.Output), err
	case "web_script":
		env := webscript.Environment{Runtime: p.webRuntime, Session: session, ExecutionTarget: p.executionTarget()}
		result, err := env.Run(ctx, webscript.Request{Action: webscript.ActionStatus, OperationID: id})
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
