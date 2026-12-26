package mcpapps

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSandboxAndCSPAreDefaultDeny(t *testing.T) {
	if Sandbox != "allow-scripts" || strings.Contains(Sandbox, "allow-same-origin") {
		t.Fatalf("sandbox = %q, must allow scripts and never same-origin", Sandbox)
	}
	csp := CSP()
	for _, want := range []string{"default-src 'none'", "connect-src 'none'", "frame-src 'none'", "object-src 'none'", "form-action 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP missing %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "*") {
		t.Fatalf("CSP must not wildcard: %s", csp)
	}
}

func TestParseRequestAllowsOnlyWhitelistedJSONRPC(t *testing.T) {
	request, err := ParseRequest([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search"}}`))
	if err != nil || request.Method != "tools/call" || string(request.ID) != "1" || !strings.Contains(string(request.Params), "search") {
		t.Fatalf("valid tools/call rejected: %+v %v", request, err)
	}
	if _, err = ParseRequest([]byte(`{"jsonrpc":"2.0","id":2,"method":"ui/initialize","params":{}}`)); err != nil {
		t.Fatalf("ui/initialize rejected: %v", err)
	}
	notification := `{"jsonrpc":"2.0","method":"ui/notifications/size-changed","params":{"height":320}}`
	if _, err = ParseRequest([]byte(notification)); err != nil {
		t.Fatalf("notification rejected: %v", err)
	}
	cases := map[string]error{
		`not json`: ErrMalformed,
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`:                                           ErrMalformed,
		`{"jsonrpc":"2.0","id":1,"method":"exec"}`:                                           ErrMethodNotAllowed,
		`{"jsonrpc":"2.0","id":1,"method":"ui/notifications/initialized"}`:                   ErrMalformed, // notification with an id
		`{"jsonrpc":"2.0","method":"tools/call"}`:                                            ErrMalformed, // request without an id
		`{"jsonrpc":"2.0","id":1,"method":"ui/open-link","params":{"url":"https://x.test"}}`: nil,
	}
	for raw, want := range cases {
		_, err := ParseRequest([]byte(raw))
		if want == nil {
			if err != nil {
				t.Fatalf("%s: unexpected error %v", raw, err)
			}
			continue
		}
		if !errors.Is(err, want) {
			t.Fatalf("%s: err = %v, want %v", raw, err, want)
		}
	}
	if _, err = ParseRequest(make([]byte, MaxMessageBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized message: %v", err)
	}
}

func TestResponsesRoundTripAndLinksStayHTTPS(t *testing.T) {
	request, err := ParseRequest([]byte(`{"jsonrpc":"2.0","id":"abc","method":"ping"}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Result(request, map[string]string{"pong": "ok"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		JSONRPC string            `json:"jsonrpc"`
		ID      json.RawMessage   `json:"id"`
		Result  map[string]string `json:"result"`
	}
	if err = json.Unmarshal(raw, &decoded); err != nil || decoded.JSONRPC != "2.0" || string(decoded.ID) != `"abc"` || decoded.Result["pong"] != "ok" {
		t.Fatalf("result response = %s (%v)", raw, err)
	}
	errorRaw, err := ErrorResponse(request.ID, -32601, "method not allowed")
	if err != nil || !strings.Contains(string(errorRaw), "-32601") {
		t.Fatalf("error response = %s (%v)", errorRaw, err)
	}
	if got, err := SafeLink("https://example.test/a?b=1"); err != nil || got != "https://example.test/a?b=1" {
		t.Fatalf("https link rejected: %q %v", got, err)
	}
	for _, link := range []string{"http://example.test", "javascript:alert(1)", "https://user:pw@example.test", "/relative"} {
		if _, err := SafeLink(link); !errors.Is(err, ErrUnsafeLink) {
			t.Fatalf("unsafe link %q accepted: %v", link, err)
		}
	}
}
