package webtools

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOptionalBrowserRendersSameOriginResources(t *testing.T) {
	socket := os.Getenv("CA_LIVE_BROWSER_SOCKET")
	if socket == "" {
		socket = filepath.Join(t.TempDir(), "unavailable.sock")
	}
	c, err := New(Config{Enabled: true, AllowedHosts: []string{"example.com"}, BrowserSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	calls := []string{}
	c.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.String())
		if req.URL.Host != "example.com" || req.Method != http.MethodGet {
			t.Fatalf("browser request escaped the authorized origin or method: %v", req.URL)
		}
		var kind, body string
		switch req.URL.Path {
		case "/":
			kind, body = "text/html", `<div id="app"></div><script src="/app.js"></script>`
		case "/app.js":
			kind, body = "text/javascript", `fetch("/lesson").then(res => res.text()).then(text => {
				document.getElementById("app").textContent = text;
			}); fetch("/write", {method:"POST"}).catch(() => {}); fetch("https://other.example/").catch(() => {});`
		case "/lesson":
			kind, body = "text/plain", "This paragraph appears only after the same-origin browser script finishes loading the lesson."
		default:
			t.Fatalf("unexpected request: %v", req.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{kind}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	})
	if _, err := c.FetchStatic(context.Background(), "https://example.com/"); err == nil || FailureOf(err).Code != CodeNeedsRender {
		t.Fatalf("static reader unexpectedly rendered a script: %v", err)
	}
	calls = nil
	page, err := c.Fetch(context.Background(), "https://example.com/")
	if os.Getenv("CA_LIVE_BROWSER_SOCKET") == "" {
		if err == nil || FailureOf(err).Code != CodeNeedsRender || len(calls) != 1 {
			t.Fatalf("offline browser did not fall back: %v, requests %v", err, calls)
		}
		return
	}
	if err != nil || !page.Rendered || !strings.Contains(page.Content, "same-origin browser script") || len(calls) != 3 {
		t.Fatalf("browser did not render the authorized resources: %+v, %v, requests %v", page, err, calls)
	}
}
