package probe

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// usageStream is one completed answer that reports what it cost, which is what a
// fallback step looks like from the provider's side.
const usageStream = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n" +
	"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":2,\"total_tokens\":12}}\n\n" +
	"data: [DONE]\n\n"

// A temporary failure moves the step to the fallback model. The usage the step
// reports has to name the model that actually served it, or the cost is booked
// against a route that never ran.
func TestFallbackStepReportsTheModelThatServedIt(t *testing.T) {
	var requested []string
	provider := &ChatCompletionsProvider{
		endpoint: "https://fixture.example/v1/chat/completions",
		key:      "fixture-key",
		client: &http.Client{Transport: multimodalTransport(func(r *http.Request) (*http.Response, error) {
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			var wire struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(raw, &wire); err != nil {
				return nil, err
			}
			requested = append(requested, wire.Model)
			if len(requested) == 1 {
				return &http.Response{StatusCode: http.StatusServiceUnavailable, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(usageStream))}, nil
		})},
	}
	agent := &Agent{config: Config{Model: "primary-model", FallbackModel: "backup-model"}, provider: provider}
	var served []string
	var usage *Usage
	_, err := agent.streamModelStep(context.Background(), 1,
		ModelRequest{Model: "primary-model", TokenParameter: "max_tokens", MaxOutputTokens: 32},
		func(ev Event) {
			if ev.Type == EventUsage && ev.Usage != nil {
				usage = ev.Usage
				served = append(served, ev.Model)
			}
		})
	if err != nil {
		t.Fatalf("fallback step failed: %v", err)
	}
	if len(requested) != 2 || requested[0] != "primary-model" || requested[1] != "backup-model" {
		t.Fatalf("requested models = %v, want one try on each route", requested)
	}
	if len(served) != 1 || served[0] != "backup-model" {
		t.Fatalf("reported models = %v, want the fallback that answered", served)
	}
	if usage == nil || usage.InputTokens != 10 || usage.OutputTokens != 2 {
		t.Fatalf("usage = %+v, want what the fallback reported", usage)
	}
}

// A permanent failure is not retried on the fallback: the fallback exists for
// temporary trouble, and masking a real error would hide it.
func TestFallbackIsNotUsedForAPermanentFailure(t *testing.T) {
	calls := 0
	provider := &ChatCompletionsProvider{
		endpoint: "https://fixture.example/v1/chat/completions",
		key:      "fixture-key",
		client: &http.Client{Transport: multimodalTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		})},
	}
	agent := &Agent{config: Config{Model: "primary-model", FallbackModel: "backup-model"}, provider: provider}
	if _, err := agent.streamModelStep(context.Background(), 1,
		ModelRequest{Model: "primary-model", TokenParameter: "max_tokens", MaxOutputTokens: 32},
		func(Event) {}); err == nil {
		t.Fatal("a rejected request must fail")
	}
	if calls != 1 {
		t.Fatalf("provider calls = %d, want no fallback attempt on a permanent failure", calls)
	}
}
