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

type fixtureGuestDriver struct {
	guest  *fixtureGuest
	starts int
}

func (d *fixtureGuestDriver) Start(_ context.Context, b *hypercall.Broker) (vmruntime.Instance, error) {
	d.starts++
	d.guest = &fixtureGuest{scope: b.Scope()}
	return d.guest, nil
}

func TestRouterManagedGuestValidatesBeforeStartingAndReuses(t *testing.T) {
	driver := &fixtureGuestDriver{}
	manager, err := vmruntime.NewManager(vmruntime.ManagerConfig{Backend: "rootless_oci", MaxInstances: 1, MemoryQuotaBytes: 384 << 20,
		Factory: func(scope hypercall.Scope) (vmruntime.Driver, *hypercall.Broker, error) {
			broker, err := hypercall.New(scope, hypercall.Options{
				Permit: func(context.Context, hypercall.Scope, hypercall.Opcode) bool { return false },
				Audit:  func(hypercall.AuditRecord) error { return nil },
			})
			return driver, broker, err
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	router := ToolRouter{ServerSandbox: VMTarget{Manager: manager}}
	target, err := router.Resolve(TargetServerSandbox)
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`{"command":"fixture"}`)
	req := ExecRequest{OperationID: "job-1", SessionID: "session", RoleID: "role", ToolName: "workspace_shell", ArgsJSON: raw}
	emit := func(ExecEvent) {}
	if err := target.ExecuteStream(t.Context(), req, emit); err == nil || driver.starts != 0 {
		t.Fatal("unadmitted request started guest")
	}
	req.RequestSHA256 = fmt.Sprintf("%x", sha256.Sum256(raw))
	for n := range 3 {
		req.OperationID = fmt.Sprintf("job-%d", n)
		if err := target.ExecuteStream(t.Context(), req, emit); err != nil {
			t.Fatal(err)
		}
	}
	if driver.starts != 1 || driver.guest.calls != 3 {
		t.Fatal("router did not reuse guest")
	}
	if status := manager.Status("session", "role"); status.InstanceState != "ready" || status.ActiveTasks != 0 {
		t.Fatalf("wrong status: %+v", status)
	}
}
