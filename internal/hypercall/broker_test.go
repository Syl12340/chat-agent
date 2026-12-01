package hypercall

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
)

func wireCall(t *testing.T, broker *Broker, request Request) Response {
	t.Helper()
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	go func() { done <- broker.ServeConn(t.Context(), server) }()
	reply, err := Call(client, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	return reply
}

func TestScopedHypercallApprovalAndProjection(t *testing.T) {
	scope := Scope{InstanceID: "guest-1", SessionID: "session-1", RoleID: "assistant"}
	var audit []AuditRecord
	var approval Approval
	calls := 0
	broker, err := New(scope, Options{
		Permit: func(_ context.Context, admitted Scope, opcode Opcode) bool {
			return admitted == scope && opcode != NetEgress
		},
		Audit: func(record AuditRecord) error {
			audit = append(audit, record)
			return nil
		},
		Status: func(_ context.Context, admitted Scope) (any, error) {
			return map[string]any{
				"session": admitted.SessionID, "api_key": "synthetic-opaque",
				"notes": []string{"ready", "Bearer test.mock.token", "sk-fixtureOnly123"},
			}, nil
		},
		Actions: map[string]func(context.Context, Scope, string) (any, error){
			"restart-fixture": func(_ context.Context, admitted Scope, id string) (any, error) {
				calls++
				if admitted != scope || id != "action-1" {
					return nil, errors.New("wrong execution scope")
				}
				return map[string]bool{"restarted": true}, nil
			},
		},
		VerifyApproval: func(_ context.Context, received Approval) error {
			if received != approval || approval.RequestID == "" {
				return errors.New("no matching human approval")
			}
			approval = Approval{}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	read := wireCall(t, broker, Request{ID: "status", Opcode: HostStatus})
	if read.Status != "ok" || !strings.Contains(string(read.Data), "session-1") ||
		strings.Contains(string(read.Data), "opaque") || strings.Contains(string(read.Data), "fixtureOnly") ||
		strings.Contains(string(read.Data), "mock.token") {
		t.Fatalf("incorrect status projection: %+v", read)
	}
	if reply := wireCall(t, broker, Request{ID: "egress", Opcode: NetEgress}); reply.Code != "CAPABILITY_DENIED" {
		t.Fatalf("unexpected egress reply: %+v", reply)
	}
	request := Request{ID: "action-1", Opcode: HostAction, Action: "restart-fixture", Reason: "synthetic"}
	pending := wireCall(t, broker, request)
	if pending.Status != "awaiting_approval" || calls != 0 {
		t.Fatalf("action ran without approval: %+v, calls %d", pending, calls)
	}
	expected := Approval{Scope: scope, RequestID: request.ID, Digest: pending.Digest, Action: request.Action}
	if _, err := broker.Approve(t.Context(), expected); err == nil {
		t.Fatal("action ran without a host-issued ticket")
	}
	approval = expected
	if result, err := broker.Approve(t.Context(), expected); err != nil || result.Status != "ok" || calls != 1 {
		t.Fatalf("approved action did not settle: %+v, %v", result, err)
	}
	if result := wireCall(t, broker, request); result.Status != "ok" || calls != 1 {
		t.Fatalf("matching replay did not return saved outcome: %+v", result)
	}
	request.Reason = "different arguments"
	if result := wireCall(t, broker, request); result.Code != "REQUEST_ID_CONFLICT" {
		t.Fatalf("different request reused an ID: %+v", result)
	}
	malformed := Request{ID: "action-2", Opcode: HostAction, Action: "restart-fixture",
		Reason: "synthetic", Params: json.RawMessage(`{"scope":"other"}`)}
	if result := wireCall(t, broker, malformed); result.Code != "ACTION_DENIED" {
		t.Fatalf("guest operands entered host action: %+v", result)
	}
	if calls != 1 || len(audit) != 7 {
		t.Fatalf("unexpected execution/audit counts: %d / %d", calls, len(audit))
	}
}
