package webtools

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// A download is not a page read: it has its own size budget (the caller's) and its own
// Accept header, and neither may be narrowed by the page reader's bounds.
func TestDownloadKeepsItsOwnLimitAndAccept(t *testing.T) {
	client, err := New(Config{Enabled: true, AllowedHosts: []string{"files.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// Larger than the page limit on purpose: a document download is allowed to be.
	body := strings.Repeat("x", 400<<10)
	accepts := []string{}
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		accepts = append(accepts, req.Header.Get("Accept"))
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/octet-stream"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})

	data, kind, err := client.Download(context.Background(), "https://files.example/report.pdf", 1<<20)
	if err != nil {
		t.Fatalf("download within its budget failed: %v", err)
	}
	if len(data) != len(body) {
		t.Fatalf("download read %d of %d bytes: the page limit was applied to a file", len(data), len(body))
	}
	if kind != "application/octet-stream" {
		t.Fatalf("content type = %q", kind)
	}
	if len(accepts) == 0 || accepts[0] != "*/*" {
		t.Fatalf("a download should accept any payload, got %q", accepts)
	}

	_, _, err = client.Download(context.Background(), "https://files.example/report.pdf", 100<<10)
	if failure := FailureOf(err); failure == nil || failure.Code != CodeOutputTruncated {
		t.Fatalf("a file larger than the caller's budget must be reported, got %v", err)
	}
}
