package execplane

import (
	"context"
	"encoding/json"
	"errors"
)

type TargetKind string

const (
	TargetServerSandbox TargetKind = "server_sandbox"
	TargetLocalDevice   TargetKind = "local_device"
)

type ExecRequest struct {
	OperationID   string
	RequestSHA256 string
	SessionID     string
	RoleID        string
	ToolName      string
	ArgsJSON      json.RawMessage
	Profile       string
	TimeoutSec    int
}

type ExecEvent struct {
	Type       string
	Chunk      string
	ResultJSON json.RawMessage
}

// ExecutionTarget implementations run only after Core admits the operation.
type ExecutionTarget interface {
	Kind() TargetKind
	ID() string
	ExecuteStream(context.Context, ExecRequest, func(ExecEvent)) error
}

type ToolRouter struct {
	ServerSandbox ExecutionTarget
	LocalDevice   ExecutionTarget
}

// Resolve uses an explicit workspace selection and never runs the same
// request on another machine just because its intended target is unavailable.
func (r ToolRouter) Resolve(kind TargetKind) (ExecutionTarget, error) {
	var target ExecutionTarget
	switch kind {
	case TargetServerSandbox:
		target = r.ServerSandbox
	case TargetLocalDevice:
		target = r.LocalDevice
	}
	if target == nil || target.Kind() != kind {
		return nil, errors.New("requested execution target is not admitted")
	}
	return target, nil
}
