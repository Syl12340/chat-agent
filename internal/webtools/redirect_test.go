package webtools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// redirectFake walks a canned chain: each request is answered by location().
type redirectFake struct {
	requests []*http.Request
	location func(req *http.Request) (status int, target string)
	final    string
}

func (f *redirectFake) transport() roundTripFunc {
	return func(req *http.Request) (*http.Response, error) {
		f.requests = append(f.requests, req)
		status, target := 0, ""
		if f.location != nil {
			status, target = f.location(req)
		}
		if status != 0 {
			return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{target}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
		}
		body := f.final
		if body == "" {
			body = `<html><head><title>final</title></head><body><p>landed</p></body></html>`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
	}
}

func redirectClient(t *testing.T, hosts ...string) (*Client, *redirectFake) {
	t.Helper()
	client, err := New(Config{Enabled: true, AllowedHosts: hosts})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	fake := &redirectFake{}
	client.http.Transport = fake.transport()
	return client, fake
}

// A public HTTPS redirect is ordinary navigation and used to be reported as a wall.
// The page must land, remember where it landed, and resolve its relative links
// against the address the bytes actually came from.
func TestOperationApprovedDownloadChecksEveryHop(t *testing.T) {
	client, fake := redirectClient(t, "origin.example", "moved.example")
	fake.location = func(req *http.Request) (int, string) {
		if req.URL.Hostname() == "origin.example" {
			return http.StatusFound, "https://moved.example/archive"
		}
		return 0, ""
	}
	_, _, err := client.DownloadApproved(context.Background(), "https://origin.example/archive", 1024, []string{"origin.example"})
	if failure := FailureOf(err); failure == nil || failure.Code != CodeRedirectBlocked || len(fake.requests) != 1 {
		t.Fatalf("redirect left the operation allowlist: %v", err)
	}
	_, _, err = client.DownloadApproved(context.Background(), "https://origin.example/archive", 1024, []string{"origin.example", "moved.example"})
	if err != nil || len(fake.requests) != 3 {
		t.Fatalf("approved redirect failed: %v", err)
	}
}

func TestPublicRedirectIsFollowed(t *testing.T) {
	client, fake := redirectClient(t, "origin.example", "moved.example")
	fake.location = func(req *http.Request) (int, string) {
		if req.URL.Hostname() == "origin.example" {
			return http.StatusMovedPermanently, "https://moved.example/docs/page"
		}
		return 0, ""
	}
	fake.final = `<html><body><a href="guide.html">指南</a><p>正文</p></body></html>`

	page, err := client.Fetch(context.Background(), "https://origin.example/docs/page")
	if err != nil {
		t.Fatalf("a public redirect must be followed: %v", err)
	}
	if page.URL != "https://moved.example/docs/page" {
		t.Fatalf("the observation must name where it landed: %q", page.URL)
	}
	if page.RequestedURL != "https://origin.example/docs/page" {
		t.Fatalf("the requested address was lost: %q", page.RequestedURL)
	}
	if len(page.Redirects) != 1 || page.Redirects[0] != "moved.example/docs/page" {
		t.Fatalf("hops were not recorded: %v", page.Redirects)
	}
	// The relative link belongs to the document that was served, not to the address
	// that redirected to it.
	for _, link := range page.Links {
		if link.URL != "https://moved.example/docs/guide.html" {
			t.Fatalf("relative link resolved against the wrong base: %q", link.URL)
		}
	}
	if len(fake.requests) != 2 {
		t.Fatalf("expected exactly one hop, got %d requests", len(fake.requests))
	}
}

func TestPublicPageCanRedirectToHTTP(t *testing.T) {
	client, fake := redirectClient(t, "origin.example")
	client.allowHTTP = true
	fake.location = func(req *http.Request) (int, string) {
		if req.URL.Scheme == "https" {
			return http.StatusFound, "http://origin.example/plain"
		}
		return 0, ""
	}
	fake.final = "<p>public page</p>"
	page, err := client.Fetch(context.Background(), "https://origin.example/")
	if err != nil || page.URL != "http://origin.example/plain" || len(fake.requests) != 2 {
		t.Fatalf("public HTTP hop was not read: %+v %v", page, err)
	}
	u, err := parseURL("https://origin.example/")
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.get(context.Background(), u, requestSpec{policy: &requestPolicy{allowlist: false}})
	if failure := FailureOf(err); failure == nil || failure.Code != CodeRedirectBlocked || len(fake.requests) != 3 {
		t.Fatalf("search transport must refuse plain HTTP, got %v", err)
	}
}

// A redirect to a private or reserved address used to be caught only because every
// redirect was refused. It still must be, now per hop.
func TestRedirectToAPrivateAddressIsRefused(t *testing.T) {
	for _, target := range []string{"https://127.0.0.1/admin", "https://[::1]/admin", "https://169.254.169.254/latest", "https://10.0.0.7/"} {
		client, fake := redirectClient(t, "origin.example")
		fake.location = func(*http.Request) (int, string) { return http.StatusFound, target }
		_, err := client.Fetch(context.Background(), "https://origin.example/")
		failure := FailureOf(err)
		if failure == nil || failure.Code != CodeRedirectBlocked {
			t.Fatalf("%s: private hop not refused: %v", target, err)
		}
		if len(fake.requests) != 1 {
			t.Fatalf("%s: refused hop reached the transport", target)
		}
	}
}

// A chain that never lands is a loop, and the number of hops is bounded.
func TestRedirectLoopIsBounded(t *testing.T) {
	client, fake := redirectClient(t, "loop.example")
	fake.location = func(req *http.Request) (int, string) {
		return http.StatusFound, "https://loop.example/again"
	}
	_, err := client.Fetch(context.Background(), "https://loop.example/start")
	failure := FailureOf(err)
	if failure == nil || failure.Code != CodeRedirectBlocked {
		t.Fatalf("a loop must be refused: %v", err)
	}
	if len(fake.requests) != maxRedirects+1 {
		t.Fatalf("expected the initial request plus %d hops, got %d", maxRedirects, len(fake.requests))
	}
}

// A configured allowlist narrows what may be read, and a redirect must not be the
// way around it.
func TestRedirectCannotLeaveTheAllowlist(t *testing.T) {
	client, fake := redirectClient(t, "allowed.example")
	fake.location = func(*http.Request) (int, string) { return http.StatusFound, "https://outside.example/" }
	_, err := client.Fetch(context.Background(), "https://allowed.example/")
	failure := FailureOf(err)
	if failure == nil || failure.Code != CodeRedirectBlocked {
		t.Fatalf("an off-allowlist hop must be refused: %v", err)
	}
	if len(fake.requests) != 1 {
		t.Fatal("the off-allowlist hop reached the transport")
	}
}

// Credentials belong to the site they were issued for.
func TestCrossSiteRedirectDropsCredentials(t *testing.T) {
	client, fake := redirectClient(t, "origin.example", "moved.example")
	fake.location = func(req *http.Request) (int, string) {
		if req.URL.Hostname() == "origin.example" {
			return http.StatusFound, "https://moved.example/next"
		}
		return 0, ""
	}
	target, err := parseURL("https://origin.example/start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.get(context.Background(), target, requestSpec{agent: browserAgent, key: "secret-key", limit: pageLimit, policy: &requestPolicy{allowlist: true}}); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("expected a followed hop, got %d requests", len(fake.requests))
	}
	if got := fake.requests[0].Header.Get("Authorization"); got != "Bearer secret-key" {
		t.Fatalf("the first site should have received its credential: %q", got)
	}
	if got := fake.requests[1].Header.Get("Authorization"); got != "" {
		t.Fatalf("the second site received the first site's credential: %q", got)
	}
}

// A fragment in a Location header points inside the next document. It must not be
// sent as part of the request, and it must not become a second request.
func TestFragmentOnARedirectTargetIsNotSent(t *testing.T) {
	client, fake := redirectClient(t, "origin.example", "moved.example")
	fake.location = func(req *http.Request) (int, string) {
		if req.URL.Hostname() == "origin.example" {
			return http.StatusFound, "https://moved.example/final#section-3"
		}
		return 0, ""
	}
	if _, err := client.Fetch(context.Background(), "https://origin.example/start"); err != nil {
		t.Fatal(err)
	}
	if len(fake.requests) != 2 {
		t.Fatalf("expected one redirect, got %d requests", len(fake.requests))
	}
	if got := fake.requests[1].URL.Fragment; got != "" {
		t.Fatalf("fragment was sent to the server: %q", got)
	}
	if got := fake.requests[1].URL.String(); got != "https://moved.example/final" {
		t.Fatalf("request target = %q", got)
	}
}

// A download is a request like any other: the same hop policy applies, so a file
// link cannot be followed somewhere a page could not go.
func TestDownloadUsesTheSameRedirectPolicy(t *testing.T) {
	client, fake := redirectClient(t, "files.example")
	fake.location = func(*http.Request) (int, string) { return http.StatusFound, "https://127.0.0.1/private" }
	if _, _, err := client.Download(context.Background(), "https://files.example/file.zip", 1<<20); err == nil {
		t.Fatal("a download redirect to a private address must be refused")
	}
	if len(fake.requests) != 1 {
		t.Fatal("the refused hop was requested")
	}
}

// The shared helper's other callers were designed around one fixed address, so its
// contract is pinned here: teaching it to follow redirects would change subsystems
// this package does not own.
func TestSharedHelperStillRefusesRedirects(t *testing.T) {
	shared := NewPublicHTTPClient()
	fake := &redirectFake{location: func(*http.Request) (int, string) { return http.StatusFound, "https://moved.example/" }}
	shared.Transport = fake.transport()
	response, err := shared.Get("https://origin.example/")
	if err == nil {
		response.Body.Close()
		t.Fatal("the shared helper must not follow redirects")
	}
	if len(fake.requests) != 1 {
		t.Fatalf("the redirect was followed: %d requests", len(fake.requests))
	}
	if failure := FailureOf(err); failure == nil || failure.Code != CodeRedirectBlocked {
		t.Fatalf("mapping renamed the failure: %v", err)
	}
}
