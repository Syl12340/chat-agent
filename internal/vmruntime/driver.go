// Package vmruntime contains guest execution backends. Core must choose one
// explicitly and pass a broker bound to the authorized instance.
package vmruntime

import (
	"context"
	"errors"
	"io"

	"chat-agent/internal/hypercall"
)

var ErrUnavailable = errors.New("SANDBOX_UNAVAILABLE")

type Driver interface {
	Start(context.Context, *hypercall.Broker) (Instance, error)
}

type Instance interface {
	Scope() hypercall.Scope
	// Shell returns the guest command's exit code. Transport or cancellation
	// errors come back separately. Output is plain data and may be truncated.
	Shell(ctx context.Context, script string, stdout, stderr io.Writer) (Result, error)
	Close(context.Context) error
}

// Inspector verifies that an existing guest is still running without executing
// a user command. Inspection never creates or restarts an instance.
type Inspector interface {
	Inspect(context.Context) error
}

type Result struct {
	ExitCode  int  `json:"exit_code"`
	Truncated bool `json:"truncated"`
}
