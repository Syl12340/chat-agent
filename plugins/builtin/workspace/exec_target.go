package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"chat-agent/internal/execplane"
	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
)

func (p *Plugin) executeShellTarget(ctx context.Context, raw json.RawMessage) (pluginapi.Result, error) {
	request := execplane.ExecRequest{
		OperationID: probe.ToolOperationID(ctx), SessionID: probe.ToolSessionID(ctx),
		ToolName: "workspace_shell", ArgsJSON: raw, RequestSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
	}
	target, err := (execplane.ToolRouter{ServerSandbox: execplane.SandboxTarget{
		Dispatch: func(ctx context.Context, execution execplane.ExecRequest, emit func(execplane.ExecEvent)) error {
			result, err := p.shell(ctx, execution.ArgsJSON)
			if err == nil {
				emit(execplane.ExecEvent{Type: "done", ResultJSON: json.RawMessage(result.Output)})
			}
			return err
		},
	}}).Resolve(execplane.TargetServerSandbox)
	if err != nil {
		return pluginapi.Result{}, err
	}
	var result pluginapi.Result
	err = target.ExecuteStream(ctx, request, func(event execplane.ExecEvent) {
		if event.Type == "done" {
			result.Output = string(event.ResultJSON)
		}
	})
	return result, err
}
