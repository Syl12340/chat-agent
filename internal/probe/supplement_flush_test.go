package probe

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A correction that arrives while a turn is running is normally written into the
// transcript by the next assembly. A turn that ends before that never gets there,
// and the person's words would exist only in the turn record - visible in a list,
// absent from the conversation, unknown to the next turn.
func TestFlushSupplementsKeepsUnappliedCorrections(t *testing.T) {
	session := NewSession()
	c := DefaultConfig()
	c.Demo = true
	c.RoleID, c.SessionID = "companion", "session-flush"
	agent, err := New(c, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.append(Message{Role: "user", Content: "opening"}); err != nil {
		t.Fatal(err)
	}
	if !agent.AddSupplement("req-1", "also do this") {
		t.Fatal("the supplement was refused")
	}
	if len(session.Messages()) != 1 {
		t.Fatal("a pending correction must not be in the transcript yet")
	}
	if err := agent.FlushSupplements(); err != nil {
		t.Fatal(err)
	}
	messages := session.Messages()
	if len(messages) != 2 {
		t.Fatalf("messages = %d, want the correction appended", len(messages))
	}
	if messages[1].Role != "user" || messages[1].Content != "also do this" || messages[1].Origin != supplementOrigin {
		t.Fatalf("flushed message = %#v", messages[1])
	}
	// Flushing twice must not duplicate: the second call has nothing left.
	if err := agent.FlushSupplements(); err != nil {
		t.Fatal(err)
	}
	if len(session.Messages()) != 2 {
		t.Fatal("a second flush duplicated the correction")
	}
}

// A user message may not follow a tool call whose results are missing. Writing one
// there would make every later request malformed, so the flush declines and the
// words stay in the turn record.
func TestFlushSupplementsRefusesAfterAnUnansweredToolCall(t *testing.T) {
	session := NewSession()
	c := DefaultConfig()
	c.Demo = true
	c.RoleID, c.SessionID = "companion", "session-flush-tool"
	agent, err := New(c, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := session.append(
		Message{Role: "user", Content: "go"},
		Message{Role: "assistant", ToolCalls: []ToolCall{{ID: "call-1", Function: FunctionCall{Name: "web_search", Arguments: "{}"}}}},
	); err != nil {
		t.Fatal(err)
	}
	if !agent.AddSupplement("req-2", "stop") {
		t.Fatal("the supplement was refused")
	}
	before := len(session.Messages())
	if err := agent.FlushSupplements(); err != nil {
		t.Fatal(err)
	}
	if len(session.Messages()) != before {
		t.Fatal("a user message was written after an unanswered tool call")
	}
}

// The turn path and the interrupted-message path must not fight: a stopped turn
// keeps its text, and a correction it never applied still lands after it.
func TestInterruptedTurnStillFlushesTheCorrection(t *testing.T) {
	session := NewSession()
	c := DefaultConfig()
	c.Model, c.Provider = "fixture", &partialThenCancelProvider{}
	c.RoleID, c.SessionID, c.Timeout = "companion", "session-both", time.Second
	agent, err := New(c, session)
	if err != nil {
		t.Fatal(err)
	}
	if !agent.AddSupplement("req-3", "补充一句") {
		t.Fatal("the supplement was refused")
	}
	if err := Run(context.Background(), agent, time.Second, "hello", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("run error = %v", err)
	}
	if err := agent.FlushSupplements(); err != nil {
		t.Fatal(err)
	}
	messages := session.Messages()
	var interrupted, supplement bool
	for _, message := range messages {
		if message.Role == "assistant" && message.Interrupted {
			interrupted = true
		}
		if message.Role == "user" && message.Origin == supplementOrigin {
			supplement = true
		}
	}
	if !interrupted || !supplement {
		t.Fatalf("want both the stopped prefix and the correction, got %#v", messages)
	}
}

type partialThenCancelProvider struct{}

func (p *partialThenCancelProvider) Stream(_ context.Context, _ ModelRequest, emit func(Event)) (Message, error) {
	emit(Event{Type: EventTextDelta, Text: "half"})
	return Message{}, context.Canceled
}
