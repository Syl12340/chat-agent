package execplane

import "context"

type SandboxTarget struct {
	Dispatch func(context.Context, ExecRequest, func(ExecEvent)) error
}

func (SandboxTarget) Kind() TargetKind { return TargetServerSandbox }
func (SandboxTarget) ID() string       { return "server" }

func (t SandboxTarget) ExecuteStream(ctx context.Context, req ExecRequest, emit func(ExecEvent)) error {
	return t.Dispatch(ctx, req, emit)
}
