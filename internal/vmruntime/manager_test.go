package vmruntime

import (
	"context"
	"errors"
	"io"
	"testing"

	"chat-agent/internal/hypercall"
)

type fixtureDriver struct {
	instance *fixtureInstance
	starts   int
}

func (d *fixtureDriver) Start(_ context.Context, broker *hypercall.Broker) (Instance, error) {
	d.starts++
	d.instance = &fixtureInstance{scope: broker.Scope()}
	return d.instance, nil
}

type fixtureInstance struct {
	scope      hypercall.Scope
	closeErr   error
	closed     int
	inspectErr error
}

func (i *fixtureInstance) Inspect(context.Context) error { return i.inspectErr }

func (i *fixtureInstance) Scope() hypercall.Scope { return i.scope }
func (i *fixtureInstance) Shell(context.Context, string, io.Writer, io.Writer) (Result, error) {
	return Result{}, nil
}
func (i *fixtureInstance) Close(context.Context) error { i.closed++; return i.closeErr }

func fixtureManager(t *testing.T) (*Manager, *fixtureDriver) {
	t.Helper()
	d := &fixtureDriver{}
	m, err := NewManager(ManagerConfig{Backend: "rootless_oci", MaxInstances: 1, MemoryQuotaBytes: 384 << 20,
		Capabilities: Capabilities{WritableRootFS: true}, Factory: func(scope hypercall.Scope) (Driver, *hypercall.Broker, error) {
			b, err := hypercall.New(scope, hypercall.Options{Permit: func(context.Context, hypercall.Scope, hypercall.Opcode) bool { return false }, Audit: func(hypercall.AuditRecord) error { return nil }})
			return d, b, err
		}})
	if err != nil {
		t.Fatal(err)
	}
	return m, d
}

func TestManagerReusesScopedInstanceAndReservesCapacity(t *testing.T) {
	m, d := fixtureManager(t)
	var id string
	for range 3 {
		lease, err := m.Acquire(t.Context(), "session", "role")
		if err != nil {
			t.Fatal(err)
		}
		if id != "" && id != lease.Instance.Scope().InstanceID {
			t.Fatal("instance changed")
		}
		id = lease.Instance.Scope().InstanceID
		if _, err := m.Acquire(t.Context(), "session", "role"); !errors.Is(err, ErrBusy) {
			t.Fatalf("parallel command: %v", err)
		}
		if err := m.DestroyIdle(t.Context(), "session", "role"); !errors.Is(err, ErrBusy) || lease.Context.Err() != nil {
			t.Fatalf("interactive reset interrupted the active lease: %v", err)
		}
		if _, err := m.Acquire(t.Context(), "session", "other-role"); !errors.Is(err, ErrQuota) {
			t.Fatalf("role leaked or quota bypassed: %v", err)
		}
		lease.Release(nil)
	}
	if d.starts != 1 || m.Status("session", "role").InstanceState != "ready" {
		t.Fatal("guest was not reused")
	}
	if err := m.Destroy(t.Context(), "session", "role"); err != nil {
		t.Fatal(err)
	}
	if d.instance.closed != 1 || m.Status("session", "role").InstanceState != "stopped" {
		t.Fatal("guest not destroyed")
	}
}

func TestManagerFailureRequiresExplicitCleanup(t *testing.T) {
	m, d := fixtureManager(t)
	lease, err := m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatal(err)
	}
	lease.Release(errors.New("transport disconnected"))
	if _, err := m.Acquire(t.Context(), "session", "role"); !errors.Is(err, ErrDisconnected) {
		t.Fatalf("unexpected retry: %v", err)
	}
	d.instance.closeErr = errors.New("cleanup unavailable")
	if err := m.Destroy(t.Context(), "session", "role"); err == nil {
		t.Fatal("lost failed cleanup")
	}
	if _, err := m.Acquire(t.Context(), "other", "role"); !errors.Is(err, ErrQuota) {
		t.Fatal("released capacity before cleanup")
	}
	d.instance.closeErr = nil
	if err := m.Destroy(t.Context(), "session", "role"); err != nil {
		t.Fatal(err)
	}
	lease, err = m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatal(err)
	}
	lease.Release(nil)
	if d.starts != 2 {
		t.Fatal("explicit recovery did not start a new instance")
	}
}

func TestManagerDestroyWaitsForCancellation(t *testing.T) {
	m, d := fixtureManager(t)
	lease, err := m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatal(err)
	}
	joined := make(chan struct{})
	go func() { <-lease.Context.Done(); lease.Release(lease.Context.Err()); close(joined) }()
	if err := m.Destroy(t.Context(), "session", "role"); err != nil {
		t.Fatal(err)
	}
	<-joined
	if d.instance.closed != 1 {
		t.Fatal("cleanup not called")
	}
}

func TestManagerDisconnectedGuestIsNotRecreated(t *testing.T) {
	m, d := fixtureManager(t)
	lease, err := m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatal(err)
	}
	lease.Release(nil)
	d.instance.inspectErr = errors.New("container stopped")
	if _, err := m.Acquire(t.Context(), "session", "role"); !errors.Is(err, ErrDisconnected) {
		t.Fatalf("missing disconnection: %v", err)
	}
	if d.starts != 1 || m.Status("session", "role").InstanceState != "degraded" {
		t.Fatal("silently restarted guest")
	}
	if err := m.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire(t.Context(), "session", "role"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("admitted work after shutdown")
	}
}

type failingStartDriver struct {
	failFirst bool
	starts    int
}

func (d *failingStartDriver) Start(_ context.Context, broker *hypercall.Broker) (Instance, error) {
	d.starts++
	if d.failFirst && d.starts == 1 {
		return nil, errors.New("podman start failed")
	}
	return &fixtureInstance{scope: broker.Scope()}, nil
}

func TestManagerStartFailureDoesNotLeakCapacity(t *testing.T) {
	d := &failingStartDriver{failFirst: true}
	m, err := NewManager(ManagerConfig{
		Backend:          "rootless_oci",
		MaxInstances:     2,
		MemoryQuotaBytes: 384 << 20,
		Factory: func(scope hypercall.Scope) (Driver, *hypercall.Broker, error) {
			b, err := hypercall.New(scope, hypercall.Options{
				Permit: func(context.Context, hypercall.Scope, hypercall.Opcode) bool { return false },
				Audit:  func(hypercall.AuditRecord) error { return nil },
			})
			return d, b, err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire(t.Context(), "session", "role"); err == nil {
		t.Fatal("expected start failure")
	}
	if m.Status("session", "role").InstanceState != "stopped" {
		t.Fatalf("failed start left entry state %q", m.Status("session", "role").InstanceState)
	}
	lease, err := m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatalf("subsequent acquire blocked after start failure: %v", err)
	}
	if _, err := m.Acquire(t.Context(), "other", "role"); !errors.Is(err, ErrQuota) {
		t.Fatalf("expected rootless_oci MaxInstances clamped to 1, got: %v", err)
	}
	lease.Release(nil)
}

func TestManagerCleanTimeoutKeepsInstanceReady(t *testing.T) {
	m, d := fixtureManager(t)
	lease, err := m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatal(err)
	}
	lease.Release(context.DeadlineExceeded)
	if m.Status("session", "role").InstanceState != "ready" {
		t.Fatalf("clean timeout degraded instance: %s", m.Status("session", "role").InstanceState)
	}
	lease, err = m.Acquire(t.Context(), "session", "role")
	if err != nil {
		t.Fatalf("expected healthy instance reuse after clean timeout, got %v", err)
	}
	if d.starts != 1 {
		t.Fatalf("expected 1 start, got %d", d.starts)
	}
	lease.Release(errors.Join(context.DeadlineExceeded, ErrDisconnected))
	if m.Status("session", "role").InstanceState != "degraded" {
		t.Fatalf("disconnected timeout should degrade instance, got %s", m.Status("session", "role").InstanceState)
	}
}
