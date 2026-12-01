package execplane

import "context"

type LocalTarget struct {
	DeviceID string
	Dispatch func(context.Context, ExecRequest, func(ExecEvent)) error
}

func (LocalTarget) Kind() TargetKind { return TargetLocalDevice }
func (t LocalTarget) ID() string     { return t.DeviceID }

func (t LocalTarget) ExecuteStream(ctx context.Context, req ExecRequest, emit func(ExecEvent)) error {
	return t.Dispatch(ctx, req, emit)
}
