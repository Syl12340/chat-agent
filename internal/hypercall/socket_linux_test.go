package hypercall

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUnixSocketAndExclusiveLedger(t *testing.T) {
	dir, err := os.MkdirTemp("", "cah-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	scope := Scope{InstanceID: "guest-test", SessionID: "session-test", RoleID: "role-test"}
	audit, closeAudit, err := CreateAudit(dir, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAudit()
	if redeclare, closeDuplicate, err := CreateAudit(dir, scope); err == nil {
		_ = closeDuplicate()
		t.Fatalf("audit ID was reused: %t", redeclare != nil)
	}
	broker, err := New(scope, Options{
		Permit: func(context.Context, Scope, Opcode) bool { return true },
		Audit:  audit,
		Status: func(_ context.Context, actual Scope) (any, error) { return actual.InstanceID, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := broker.ListenUnix(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	conn, err := net.DialTimeout("unix", filepath.Join(dir, "hypercall.sock"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	reply, err := Call(conn, Request{ID: "fixture", Opcode: HostStatus})
	if err != nil || string(reply.Data) != `"guest-test"` {
		t.Fatalf("socket round trip: %+v, %v", reply, err)
	}
	stop()
	if _, err := os.Stat(filepath.Join(dir, "hypercall.sock")); !os.IsNotExist(err) {
		t.Fatalf("socket still present after shutdown: %v", err)
	}
}
