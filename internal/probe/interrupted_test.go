package probe

import (
	"encoding/json"
	"strings"
	"testing"
)

// The interrupted flag is host bookkeeping. Providers accept a known message
// schema and reject unknown fields, so it must be stripped exactly like ID and
// Origin before a request is built.
func TestInterruptedIsStrippedFromTheModelRequest(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "hello", ID: "m1"},
		{Role: "assistant", Content: "half an answer", ID: "m2", Interrupted: true, Origin: "proactive"},
	}
	projected := modelVisibleMessages(messages)
	for _, message := range projected {
		if message.Interrupted {
			t.Fatal("Interrupted survived the projection")
		}
		if message.ID != "" || message.Origin != "" {
			t.Fatalf("identity or origin survived: %#v", message)
		}
	}
	// The text itself has to survive: stripping the flag must not strip the words.
	if projected[1].Content != "half an answer" {
		t.Fatalf("the delivered text was lost: %q", projected[1].Content)
	}
	encoded, err := json.Marshal(projected)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "interrupted") {
		t.Fatalf("the field reached the wire: %s", encoded)
	}
}

// A message that ends normally carries no flag, so the omitempty encoding stays
// byte-identical for every existing session.
func TestCompletedMessagesAreUnchanged(t *testing.T) {
	message := Message{Role: "assistant", Content: "done"}
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "interrupted") {
		t.Fatalf("a completed message grew a field: %s", encoded)
	}
}
