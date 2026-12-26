package api

import (
	"context"
	"net"
	"testing"

	"chat-agent/internal/hypercall"
)

func wireHypercallCall(t *testing.T, broker *hypercall.Broker, request hypercall.Request) hypercall.Response {
	t.Helper()
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() { done <- broker.ServeConn(context.Background(), server) }()
	reply, err := hypercall.Call(client, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestHypercallBrokerRejectsReplayAfterRestartWithSQLStore(t *testing.T) {
	s := qqTestServer(t)
	scope := hypercall.Scope{InstanceID: "guest-1", SessionID: "session-1", RoleID: "assistant"}
	runs := 0
	options := func() hypercall.Options {
		return s.hypercallOptions(hypercall.Options{
			Permit: func(context.Context, hypercall.Scope, hypercall.Opcode) bool { return true },
			Audit:  func(hypercall.AuditRecord) error { return nil },
			Actions: map[string]func(context.Context, hypercall.Scope, string) (any, error){
				"restart-fixture": func(context.Context, hypercall.Scope, string) (any, error) {
					runs++
					return map[string]bool{"restarted": true}, nil
				},
			},
			VerifyApproval: func(context.Context, hypercall.Approval) error { return nil },
		})
	}
	first, err := hypercall.New(scope, options())
	if err != nil {
		t.Fatal(err)
	}
	request := hypercall.Request{ID: "action-restart-1", Opcode: hypercall.HostAction, Action: "restart-fixture", Reason: "synthetic"}
	pending := wireHypercallCall(t, first, request)
	if pending.Status != "awaiting_approval" {
		t.Fatalf("pending = %+v", pending)
	}
	approval := hypercall.Approval{Scope: scope, RequestID: request.ID, Digest: pending.Digest, Action: request.Action}
	if result, err := first.Approve(context.Background(), approval); err != nil || result.Status != "ok" {
		t.Fatalf("approve: %+v %v", result, err)
	}
	if runs != 1 {
		t.Fatalf("action ran %d times, want 1", runs)
	}

	// A new broker over the same SQLite store: the in-memory cache is gone,
	// but the consumed-approval receipt is not.
	restarted, err := hypercall.New(scope, options())
	if err != nil {
		t.Fatal(err)
	}
	replay := wireHypercallCall(t, restarted, request)
	if replay.Status != "denied" || replay.Code != "ACTION_ALREADY_CONSUMED" {
		t.Fatalf("replay after restart = %+v, want denied/ACTION_ALREADY_CONSUMED", replay)
	}
	if runs != 1 {
		t.Fatalf("replayed action ran again: %d", runs)
	}
}
