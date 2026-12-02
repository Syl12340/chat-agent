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

func TestScrubTextAdditionalPatterns(t *testing.T) {
	in := "Authorization: Basic dXNlcjpwYXNz\n" +
		"jwt=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NSJ9.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk\n" +
		"aws=AKIAIOSFODNN7EXAMPLE\n" +
		"dsn=postgres://alice:supersecret@db.internal:5432/app\n"
	out := ScrubText(in)
	for _, leaked := range []string{"dXNlcjpwYXNz", "eyJhbGci", "AKIAIOSFODNN7EXAMPLE", "supersecret"} {
		if strings.Contains(out, leaked) {
			t.Fatalf("ScrubText leaked %q in %q", leaked, out)
		}
	}
}

func TestBrokerApprovePanicRecoversState(t *testing.T) {
	scope := Scope{InstanceID: "guest-1", SessionID: "session-1", RoleID: "assistant"}
	panicVerify := true
	panicAction := false
	broker, err := New(scope, Options{
		Permit: func(context.Context, Scope, Opcode) bool { return true },
		Audit:  func(AuditRecord) error { return nil },
		VerifyApproval: func(context.Context, Approval) error {
			if panicVerify {
				panic("verify boom")
			}
			return nil
		},
		Actions: map[string]func(context.Context, Scope, string) (any, error){
			"act": func(context.Context, Scope, string) (any, error) {
				if panicAction {
					panic("action boom")
				}
				return map[string]bool{"ok": true}, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	req1 := Request{ID: "panic-1", Opcode: HostAction, Action: "act", Reason: "test"}
	pending1 := wireCall(t, broker, req1)
	if _, err := broker.Approve(t.Context(), Approval{Scope: scope, RequestID: req1.ID, Digest: pending1.Digest, Action: req1.Action}); err == nil {
		t.Fatal("expected error from panicked VerifyApproval")
	}
	panicVerify = false
	res1, err := broker.Approve(t.Context(), Approval{Scope: scope, RequestID: req1.ID, Digest: pending1.Digest, Action: req1.Action})
	if err != nil || res1.Status != "ok" {
		t.Fatalf("expected retry after VerifyApproval panic to succeed, got %+v, err=%v", res1, err)
	}

	panicAction = true
	req2 := Request{ID: "panic-2", Opcode: HostAction, Action: "act", Reason: "test"}
	pending2 := wireCall(t, broker, req2)
	res2, err := broker.Approve(t.Context(), Approval{Scope: scope, RequestID: req2.ID, Digest: pending2.Digest, Action: req2.Action})
	if err != nil || res2.Status != "error" || res2.Code != "OUTCOME_UNKNOWN" {
		t.Fatalf("expected OUTCOME_UNKNOWN after Action panic, got %+v, err=%v", res2, err)
	}
}
