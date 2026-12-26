package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"chat-agent/internal/presentation"
)

const surfaceTestToken = "qq-settlement-test-access-token-32+"

func surfaceActionRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+surfaceTestToken)
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func surfaceTestSession(t *testing.T, s *Server) string {
	t.Helper()
	w := surfaceActionRequest(t, s, "POST", "/api/sessions", "{}")
	if w.Code != 201 {
		t.Fatalf("create session: %d %s", w.Code, w.Body.String())
	}
	var session sessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	return session.ID
}

const surfaceTestCard = `{"view":{"protocol":"ca.presentation","version":2,"surface":"panel","id":"surf_one","title":"试算","fallback":"试算摘要","root":{"type":"stack","children":[{"type":"text","text":"当前 {{host.summary}}"}]}}}`

func TestSurfaceActionRevisionConflictAndSessionScope(t *testing.T) {
	s := qqTestServer(t)
	sessionID := surfaceTestSession(t, s)
	otherSession := surfaceTestSession(t, s)

	w := surfaceActionRequest(t, s, "POST", "/api/sessions/"+sessionID+"/surfaces", surfaceTestCard)
	if w.Code != 201 {
		t.Fatalf("create surface: %d %s", w.Code, w.Body.String())
	}
	var created persistentSurface
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Revision != 1 || created.ID != "surf_one" {
		t.Fatalf("created = %+v", created)
	}
	// The server resolves read-only host bindings before the card is shown.
	if text := created.View.Root.Children[0].Text; strings.Contains(text, "{{") || !strings.Contains(text, "个会话") {
		t.Fatalf("binding was not resolved: %q", text)
	}

	path := "/api/sessions/" + sessionID + "/surfaces/surf_one/action"
	stale := `{"surface_id":"surf_one","revision":7,"action":"next_step","payload":{"step":2},"trigger_turn":false}`
	w = surfaceActionRequest(t, s, "POST", path, stale)
	if w.Code != 409 {
		t.Fatalf("stale revision: %d %s", w.Code, w.Body.String())
	}
	var conflict struct {
		Error  string            `json:"error"`
		Latest persistentSurface `json:"latest"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.Latest.ID != "surf_one" || conflict.Latest.Revision != 1 || conflict.Latest.View.Root.Children[0].Text == "" {
		t.Fatalf("conflict must carry the latest snapshot: %+v", conflict)
	}

	good := `{"surface_id":"surf_one","revision":1,"action":"apply_params","payload":{"formula":"linear_budget","values":[3,5]},"trigger_turn":false}`
	w = surfaceActionRequest(t, s, "POST", path, good)
	if w.Code != 202 {
		t.Fatalf("accepted action: %d %s", w.Code, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["accepted"] != true || result["triggered"] != false || result["revision"] != float64(1) {
		t.Fatalf("result = %v", result)
	}

	// The same surface id in another session must not be reachable. The id is
	// derived from the request, so collisions across sessions are realistic.
	cases := []struct{ path, body string }{
		{"/api/sessions/" + otherSession + "/surfaces/surf_one/action", good},
		{"/api/sessions/" + sessionID + "/surfaces/other_surface/action",
			strings.Replace(good, `"surf_one"`, `"other_surface"`, 1)},
	}
	for _, c := range cases {
		w = surfaceActionRequest(t, s, "POST", c.path, c.body)
		if w.Code != 404 {
			t.Fatalf("cross-session/unknown surface %s: %d %s", c.path, w.Code, w.Body.String())
		}
	}
}

func TestSurfaceActionTriggersNextTurn(t *testing.T) {
	s := qqTestServer(t)
	sessionID := surfaceTestSession(t, s)
	if w := surfaceActionRequest(t, s, "POST", "/api/sessions/"+sessionID+"/surfaces", surfaceTestCard); w.Code != 201 {
		t.Fatalf("create surface: %d %s", w.Code, w.Body.String())
	}
	body := `{"surface_id":"surf_one","revision":1,"action":"select_option","payload":{"option":"plan_b"},"trigger_turn":true}`
	w := surfaceActionRequest(t, s, "POST", "/api/sessions/"+sessionID+"/surfaces/surf_one/action", body)
	if w.Code != 202 {
		t.Fatalf("trigger action: %d %s", w.Code, w.Body.String())
	}
	var result struct {
		Triggered bool   `json:"triggered"`
		TurnID    string `json:"turn_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Triggered || result.TurnID == "" {
		t.Fatalf("trigger_turn did not submit a turn: %s", w.Body.String())
	}
	if !strings.Contains(presentation.SurfaceAction{SurfaceID: "surf_one", Revision: 1, Action: "select_option",
		Payload: json.RawMessage(`{"option":"plan_b"}`)}.TurnText(), "plan_b") {
		t.Fatal("injected turn text lost the action payload")
	}
}

func TestSurfaceActionRejectsBadShape(t *testing.T) {
	s := qqTestServer(t)
	sessionID := surfaceTestSession(t, s)
	if w := surfaceActionRequest(t, s, "POST", "/api/sessions/"+sessionID+"/surfaces", surfaceTestCard); w.Code != 201 {
		t.Fatalf("create surface: %d %s", w.Code, w.Body.String())
	}
	path := "/api/sessions/" + sessionID + "/surfaces/surf_one/action"
	for _, body := range []string{
		`{"surface_id":"surf_one","revision":1,"action":"rm_rf","payload":{},"trigger_turn":false}`,
		`{"surface_id":"surf_one","revision":1,"action":"submit_form","payload":{"text":"` + strings.Repeat("长", 600) + `"},"trigger_turn":false}`,
		`{"surface_id":"surf_one","revision":1,"action":"submit_form","payload":[1,2],"trigger_turn":false}`,
		`{"surface_id":"wrong","revision":1,"action":"next_step","payload":{},"trigger_turn":false}`,
	} {
		w := surfaceActionRequest(t, s, "POST", path, body)
		if w.Code != 400 {
			t.Fatalf("bad action accepted: %d %s (%s)", w.Code, body, w.Body.String())
		}
	}
}

func TestPresentCardSelfRepairsOnceThenDegrades(t *testing.T) {
	s := qqTestServer(t)
	scope := localTaskScope{SessionID: "chat_repair", RoleID: "companion", RequestID: "req-repair-1"}
	tool := s.presentationTool(scope)
	bad := json.RawMessage(`{"view":{"surface":"panel","fallback":"摘要","root":{"type":"stack","children":[{"type":"nonsense"}]}}}`)
	_, err := tool.Execute(context.Background(), bad)
	if err == nil || !strings.Contains(err.Error(), "children[0].type") {
		t.Fatalf("first failure should name the field, got %v", err)
	}
	good := json.RawMessage(`{"view":{"surface":"panel","fallback":"摘要","root":{"type":"stack","children":[{"type":"text","text":"已修复"}]}}}`)
	result, err := tool.Execute(context.Background(), good)
	if err != nil {
		t.Fatalf("self-repair attempt failed: %v", err)
	}
	if strings.Contains(result.Output, `"degraded":true`) {
		t.Fatalf("a repaired card must not be degraded: %s", result.Output)
	}

	scope2 := localTaskScope{SessionID: "chat_repair", RoleID: "companion", RequestID: "req-repair-2"}
	tool2 := s.presentationTool(scope2)
	if _, err := tool2.Execute(context.Background(), bad); err == nil {
		t.Fatal("first invalid card should be returned as a field-level error")
	}
	result, err = tool2.Execute(context.Background(), bad)
	if err != nil {
		t.Fatalf("second failure should degrade, not error: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatal(err)
	}
	if out["degraded"] != true {
		t.Fatalf("second failure not degraded: %s", result.Output)
	}
	item, err := s.surfaceItem("chat_repair", "companion", out["surface_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if item.View.Root.Children[0].Type != "text" || item.View.Root.Children[0].Text == "" || len(item.View.Root.Children[0].Children) != 0 {
		t.Fatalf("degraded view kept structured content: %+v", item.View.Root)
	}
}
