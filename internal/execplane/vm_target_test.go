package execplane

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"chat-agent/internal/hypercall"
	"chat-agent/internal/vmruntime"
)

type fixtureGuest struct {
	scope hypercall.Scope
	calls int
}

func (i *fixtureGuest) Scope() hypercall.Scope    { return i.scope }
func (*fixtureGuest) Close(context.Context) error { return nil }
func (i *fixtureGuest) Shell(_ context.Context, _ string, stdout, stderr io.Writer) (vmruntime.Result, error) {
	i.calls++
	_, _ = stdout.Write([]byte{0xe4, 0xbd})
	_, _ = stdout.Write([]byte{0xa0})
	_, _ = io.WriteString(stderr, "fixture diagnostic")
	return vmruntime.Result{ExitCode: 4}, nil
}

func TestVMTargetBindsReceiptAndStreamsUTF8(t *testing.T) {
	guest := &fixtureGuest{scope: hypercall.Scope{InstanceID: "guest", SessionID: "session", RoleID: "role"}}
	target := VMTarget{Instance: guest}
	raw := json.RawMessage(`{"command":"fixture"}`)
	req := ExecRequest{
		OperationID: "job-1", SessionID: "other", RoleID: "role", ToolName: "workspace_shell",
		ArgsJSON: raw, RequestSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)),
	}
	var events []ExecEvent
	emit := func(event ExecEvent) { events = append(events, event) }
	if err := target.ExecuteStream(t.Context(), req, emit); err == nil || guest.calls != 0 {
		t.Fatal("foreign session reached guest")
	}
	req.SessionID = "session"
	if err := target.ExecuteStream(t.Context(), req, emit); err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Type != "stdout_delta" || events[0].Chunk != "你" ||
		events[1].Type != "stderr_delta" || events[2].Type != "done" {
		t.Fatalf("unexpected execution events: %+v", events)
	}
	var result vmruntime.Result
	if err := json.Unmarshal(events[2].ResultJSON, &result); err != nil || result.ExitCode != 4 {
		t.Fatalf("unexpected completion: %+v, %v", result, err)
	}
}
