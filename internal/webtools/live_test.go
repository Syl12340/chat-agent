package webtools

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveNetwork is the real-network check: one search against the configured
// source, one page read, and one redirect chain. It is skipped unless WEBTOOLS_LIVE
// is set, because a unit run must not depend on an external site being reachable —
// but it lives in the tree so the check can be repeated instead of remaining a line
// in a report.
//
//	WEBTOOLS_LIVE=1 go test ./internal/webtools -run TestLiveNetwork -v
func TestLiveNetwork(t *testing.T) {
	if os.Getenv("WEBTOOLS_LIVE") == "" {
		t.Skip("set WEBTOOLS_LIVE=1 to check the real network")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	client, err := New(Config{Enabled: true, SearchURL: "https://cn.bing.com/search"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	started := time.Now()
	report, results, err := client.SearchDetailed(ctx, "landlock")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	t.Logf("search: outcome=%s engine-source=%v parse=%s attempts=%+v results=%d in %s",
		report.Outcome, report.Sources, report.ParseQuality, report.Attempts, len(results), time.Since(started).Round(time.Millisecond))
	for i, result := range results {
		t.Logf("  [%d] %s | %s", i, result.Title, result.URL)
	}
	if report.Outcome != "OK" {
		t.Fatalf("search did not succeed: outcome=%s failure=%+v", report.Outcome, report.Failure)
	}
	if len(results) == 0 {
		t.Fatal("a successful search returned no candidates")
	}
	// The configured default redirects off cn.bing.com in this network; following it
	// is the behaviour this check exists for.
	if len(report.Attempts) == 0 || report.Attempts[0].Outcome != "OK" {
		t.Fatalf("unexpected attempts: %+v", report.Attempts)
	}

	// A second configured source, when the operator lists one, is a separate adapter.
	second, err := New(Config{Enabled: true, SearchURL: "https://html.duckduckgo.com/html/"})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ddgReport, ddgResults, err := second.SearchDetailed(ctx, "landlock")
	if err != nil {
		t.Fatalf("second source: %v", err)
	}
	t.Logf("second source: outcome=%s engine=%s results=%d", ddgReport.Outcome, ddgReport.Attempts[0].Engine, len(ddgResults))

	page, err := client.Fetch(ctx, "https://docs.kernel.org/userspace-api/landlock.html")
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	t.Logf("page: url=%s observed_at=%s title=%q kind=%s text=%d links=%d truncated=%v",
		page.URL, page.FetchedAt, page.Title, page.Kind, page.TextBytes, page.LinkCount, page.Truncated)
	if page.TextBytes == 0 || page.Title == "" || page.FetchedAt == "" {
		t.Fatalf("page observation is incomplete: %+v", page)
	}

	// A public redirect is followed, and the observation names where it landed.
	redirected, err := client.Fetch(ctx, "https://cn.bing.com/")
	if err != nil {
		t.Fatalf("redirecting page: %v", err)
	}
	t.Logf("redirect: requested=%s landed=%s hops=%v", redirected.RequestedURL, redirected.URL, redirected.Redirects)
	if len(redirected.Redirects) == 0 {
		t.Fatal("expected at least one followed hop")
	}
	if redirected.RequestedURL == redirected.URL {
		t.Fatal("a redirect must be visible in the observation")
	}

	// The boundary still holds in the real network.
	if _, err := client.Fetch(ctx, "https://127.0.0.1/"); err == nil {
		t.Fatal("a private destination must be refused")
	} else if code := FailureOf(err).Code; code != CodeInvalidURL && code != CodePrivateDestination {
		t.Fatalf("private destination classified as %s", code)
	}

	if !strings.Contains(page.URL, "docs.kernel.org") {
		t.Fatalf("page address = %s", page.URL)
	}
}
