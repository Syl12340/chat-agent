package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"chat-agent/internal/probe"
)

type workerTransportFunc func(*http.Request) (*http.Response, error)

func (f workerTransportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestWorkerOwnsConversationShellState(t *testing.T) {
	p, _ := open(t)
	p.worker = &shellWorker{client: &http.Client{Transport: workerTransportFunc(func(req *http.Request) (*http.Response, error) {
		var payload []byte
		switch req.URL.Path {
		case "/v1/info":
			if req.URL.Query().Get("session") != "conversation" {
				t.Error("worker info needs the conversation scope")
			}
			payload = []byte(`{"backend":"landlock","shell":"/usr/bin/bash","file_mode":"workspace-write","workdir":"nested","programs":{"bash":"/usr/bin/bash"}}`)
		case "/v1/shell":
			var call workerCall
			if err := json.NewDecoder(req.Body).Decode(&call); err != nil || call.Session != "conversation" || call.Args.Cwd != "" {
				t.Errorf("worker must resolve its own saved directory: %+v, %v", call, err)
			}
			payload = []byte(`{"status":"succeeded","operation_id":"operation","cwd":"nested"}`)
		default:
			t.Errorf("unexpected worker request: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(payload))}, nil
	})}}
	ctx := probe.ToolContext(context.Background(), "conversation", "companion", "turn", "operation")
	description := p.describeEnvironment(ctx, "conversation")
	if description.ExecutorState != "worker_ready" || description.Workdir != "nested" || description.Programs["bash"] == "" {
		t.Fatalf("lost worker facts: %+v", description)
	}
	if result, err := p.shell(ctx, json.RawMessage(`{"workspace":"server","command":"pwd"}`)); err != nil || result.Output != `{"status":"succeeded","operation_id":"operation","cwd":"nested"}` {
		t.Fatalf("shell did not use the worker: %+v, %v", result, err)
	}
}
