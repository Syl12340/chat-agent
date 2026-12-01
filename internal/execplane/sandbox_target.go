package execplane

import (
	"context"
	"errors"
)

type SandboxTarget struct {
	Dispatch func(context.Context, ExecRequest, func(ExecEvent)) error
}

func (SandboxTarget) Kind() TargetKind { return TargetServerSandbox }
func (SandboxTarget) ID() string       { return "server" }

func (t SandboxTarget) ExecuteStream(ctx context.Context, req ExecRequest, emit func(ExecEvent)) error {
	if t.Dispatch == nil {
		return errors.New("server sandbox execution is unavailable")
	}
	return t.Dispatch(ctx, req, emit)
}
