package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"chat-agent/internal/probe"
)

func TestWorkerBusy503IsRejectedNotOutcomeUnknown(t *testing.T) {
	p, _ := open(t)
	p.worker = &shellWorker{client: &http.Client{Transport: workerTransportFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable,
			Body: io.NopCloser(bytes.NewReader([]byte("shell worker is busy")))}, nil
	})}}
	ctx := probe.ToolContext(context.Background(), "conversation", "companion", "turn", "operation")
	_, err := p.shell(ctx, json.RawMessage(`{"workspace":"server","command":"pwd"}`))
	if err == nil || err.Error() != "shell worker is busy" {
		t.Fatalf("busy 503 should surface the retryable message, got %v", err)
	}
	var rejected *workerRejection
	if !errors.As(err, &rejected) || rejected.code != http.StatusServiceUnavailable {
		t.Fatalf("busy 503 should be a workerRejection(503), got %T %v", err, err)
	}
}
