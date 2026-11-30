package probe

import (
	"context"
	"encoding/json"
	"testing"
)

type externalContentProvider struct {
	t    *testing.T
	step int
}

func (p *externalContentProvider) Stream(_ context.Context, request ModelRequest, _ func(Event)) (Message, error) {
	p.step++
	call := func(id, name string) ToolCall {
		var call ToolCall
		call.ID, call.Type = id, "function"
		call.Function.Name, call.Function.Arguments = name, "{}"
		return call
	}
	switch p.step {
	case 1:
		return Message{Role: "assistant", ToolCalls: []ToolCall{call("look", "web_read"), call("parallel", "memory_write")}}, nil
	case 2:
		for _, tool := range request.Tools {
			if tool.Name == "memory_write" {
				p.t.Error("protected write offered after external tool result")
			}
		}
		return Message{Role: "assistant", ToolCalls: []ToolCall{call("later", "memory_write")}}, nil
	default:
		return Message{Role: "assistant", Content: "Reviewed."}, nil
	}
}

func TestExternalContentBlocksWritesInSameBatchAndLaterSteps(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Model = "test"
	cfg.Provider = &externalContentProvider{t: t}
	web, write := catalogTool("web_read", 1), catalogTool("memory_write", 2)
	wrote := false
	write.Execute = func(context.Context, json.RawMessage) (ToolResult, error) {
		wrote = true
		return ToolResult{Output: "saved"}, nil
	}
	cfg.Tools = []Tool{web, write}
	agent, err := New(cfg, NewSession())
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), agent, cfg.Timeout, "Review a page", nil); err != nil {
		t.Fatal(err)
	}
	if wrote {
		t.Fatal("untrusted content reached a write handler")
	}
}
