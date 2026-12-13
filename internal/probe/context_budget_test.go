package probe

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type summaryBudgetProvider struct {
	normal, summaries int
	fail              bool
}

func (p *summaryBudgetProvider) Stream(ctx context.Context, r ModelRequest, _ func(Event)) (Message, error) {
	if _, ok := ctx.Deadline(); !ok {
		return Message{}, errors.New("model step has no deadline")
	}
	if strings.HasPrefix(r.System, "Summarize") {
		p.summaries++
		if p.fail {
			return Message{}, errors.New("summary unavailable")
		}
		if len(r.Messages) != 1 || len(r.Messages[0].Content) > summaryInputLimit || !json.Valid([]byte(r.Messages[0].Content)) {
			return Message{}, errors.New("invalid summary fragment")
		}
		return Message{Role: "assistant", Content: "notes"}, nil
	}
	p.normal++
	return Message{Role: "assistant", Content: "ok"}, nil
}

func TestOversizeSummaryContinuesWithoutOrphanInput(t *testing.T) {
	s := NewSession()
	p := &summaryBudgetProvider{}
	c := DefaultConfig()
	c.Model, c.Provider, c.ContinuousRun, c.Timeout, c.KeepRecentTurns = "fixture", p, true, time.Second, 1
	a, err := New(c, s)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.append(Message{Role: "user", Content: "first"}, Message{Role: "assistant", Content: strings.Repeat("中", 90000)}); err != nil {
		t.Fatal(err)
	}
	p.fail = true
	if err = Run(context.Background(), a, c.Timeout, "second", nil); err == nil || len(s.Messages()) != 2 || s.Summary() != nil {
		t.Fatalf("failed compaction leaked history: %v", err)
	}
	p.fail = false
	if err = Run(context.Background(), a, c.Timeout, "second", nil); err != nil {
		t.Fatal(err)
	}
	if len(s.Messages()) != 4 || s.Summary() == nil || s.Summary().Covered != 2 || p.summaries < 3 || p.normal != 1 {
		t.Fatalf("lost batches: %#v", p)
	}
	if a.AddSupplement("late", "late") {
		t.Fatal("closed turn accepted a supplement")
	}
	if delta, n := s.MessagesAfter(3, s.Messages()[2].ID); n != 3 || len(delta) != 1 {
		t.Fatal("invalid history delta")
	}
	if full, n := s.MessagesAfter(3, "stale"); n != 0 || len(full) != 4 {
		t.Fatal("stale cursor must resync")
	}
}

func TestStepBudgetRetainsNewestToolGroup(t *testing.T) {
	m := []Message{{Role: "user", Content: "original task"}}
	for _, id := range []string{"a", "b", "c"} {
		m = append(m, Message{Role: "assistant", ToolCalls: []ToolCall{{ID: id, Function: FunctionCall{Name: "read"}}}}, Message{Role: "tool", ToolCallID: id, Content: strings.Repeat(id, 64000)})
	}
	trimmed := fitStepHistory(cloneMessages(m), 8192)
	n := len(trimmed)
	if n != 4 || trimmed[0].Content != "original task" || trimmed[n-2].ToolCalls[0].ID != "c" || trimmed[n-1].ToolCallID != "c" || len(trimmed[n-1].Content) > 4096 || len(m[6].Content) != 64000 {
		t.Fatal("invalid projection")
	}
}
