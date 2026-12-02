package execplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"chat-agent/internal/storage"
	"chat-agent/internal/vmruntime"
)

// VMTarget dispatches an admitted request to a specific guest. The caller
// retains responsibility for recording the operation and any final receipt.
type VMTarget struct {
	Instance vmruntime.Instance
	// Manager allows admitted sessions to reuse a scoped guest. Configure either
	// Manager or Instance, never both. No fallback to a host shell is permitted.
	Manager *vmruntime.Manager
}

func (VMTarget) Kind() TargetKind { return TargetServerSandbox }

func (t VMTarget) ID() string {
	if t.Instance == nil {
		if t.Manager != nil {
			return "managed-server-sandbox"
		}
		return ""
	}
	return t.Instance.Scope().InstanceID
}

func (t VMTarget) ExecuteStream(ctx context.Context, req ExecRequest, emit func(ExecEvent)) (execErr error) {
	if (t.Instance == nil && t.Manager == nil) || (t.Instance != nil && t.Manager != nil) || emit == nil {
		return vmruntime.ErrUnavailable
	}
	if !storage.ValidID(req.SessionID) || !storage.ValidID(req.RoleID) ||
		!storage.ValidID(req.OperationID) || req.ToolName != "workspace_shell" ||
		req.RequestSHA256 != fmt.Sprintf("%x", sha256.Sum256(req.ArgsJSON)) {
		return errors.New("operation does not match the admitted guest")
	}
	if t.Instance != nil && (req.SessionID != t.Instance.Scope().SessionID || req.RoleID != t.Instance.Scope().RoleID) {
		return errors.New("operation does not match the admitted guest")
	}
	if len(req.ArgsJSON) > 40<<10 {
		return errors.New("guest shell arguments exceed limit")
	}
	var args struct {
		Command string `json:"command"`
	}
	decoder := json.NewDecoder(bytes.NewReader(req.ArgsJSON))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&args) != nil || decoder.Decode(new(any)) != io.EOF || strings.TrimSpace(args.Command) == "" || len(args.Command) > 32<<10 || strings.ContainsRune(args.Command, 0) {
		return errors.New("invalid guest shell arguments")
	}
	timeout := req.TimeoutSec
	if timeout == 0 {
		timeout = 60
	}
	if timeout < 1 || timeout > 300 {
		return errors.New("invalid guest command timeout")
	}
	runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	instance := t.Instance
	completed := false
	if t.Manager != nil {
		lease, err := t.Manager.Acquire(runCtx, req.SessionID, req.RoleID)
		if err != nil {
			return err
		}
		defer func() {
			if !completed && execErr == nil {
				lease.Release(vmruntime.ErrDisconnected)
				return
			}
			lease.Release(execErr)
		}()
		instance, runCtx = lease.Instance, lease.Context
	}
	stdout := &guestOutput{kind: "stdout_delta", emit: emit}
	stderr := &guestOutput{kind: "stderr_delta", emit: emit}
	result, err := instance.Shell(runCtx, args.Command, stdout, stderr)
	stdout.flush()
	stderr.flush()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	emit(ExecEvent{Type: "done", ResultJSON: raw})
	completed = true
	return nil
}

type guestOutput struct {
	kind    string
	emit    func(ExecEvent)
	pending []byte
}

func (o *guestOutput) Write(p []byte) (int, error) {
	data := append(o.pending, p...)
	end := len(data)
	if end > 0 {
		start := end - 1
		for start > 0 && end-start < utf8.UTFMax && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:end]) {
			end = start
		}
	}
	if end != 0 {
		o.emit(ExecEvent{Type: o.kind, Chunk: strings.ToValidUTF8(string(data[:end]), "\uFFFD")})
	}
	o.pending = append(data[:0], data[end:]...)
	return len(p), nil
}

func (o *guestOutput) flush() {
	if len(o.pending) != 0 {
		o.emit(ExecEvent{Type: o.kind, Chunk: strings.ToValidUTF8(string(o.pending), "\uFFFD")})
		o.pending = o.pending[:0]
	}
}
