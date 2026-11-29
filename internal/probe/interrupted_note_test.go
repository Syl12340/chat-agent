package probe

import (
	"strings"
	"testing"
)

// The model must not have to guess why its own previous turn stops mid-sentence.
// The note is generated from the host record, so it is the same on every read and
// carries no invented content from the model.
func TestInterruptedPrefixIsExplained(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "写一段说明"},
		{Role: "assistant", Content: "这是一段还没写完的说", Interrupted: true},
	}
	note := interruptedPrefixNote(messages)
	if note == "" {
		t.Fatal("a trailing interrupted answer was not explained")
	}
	if !strings.Contains(note, "中断") || !strings.Contains(note, "不完整") {
		t.Fatalf("note does not describe the interruption: %q", note)
	}
	// It has to tell the model what to prefer, otherwise it can only repeat the prefix.
	if !strings.Contains(note, "优先") {
		t.Fatalf("note does not say what to prioritize: %q", note)
	}
}

// A newer user message is exactly when the note matters: without it the model may
// answer by continuing the fragment instead of addressing what the person just said.
func TestInterruptedPrefixNoteSurvivesANewerUserMessage(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "第一个问题"},
		{Role: "assistant", Content: "说到一半", Interrupted: true},
		{Role: "user", Content: "换个话题"},
	}
	if note := interruptedPrefixNote(messages); note == "" {
		t.Fatal("the interrupted answer was not explained after a new user message")
	}
}

// The note describes the turn in view. Once a later answer completed normally, the
// older fragment is history and announcing it would become a standing instruction.
func TestInterruptedPrefixNoteIgnoresAnOlderFragment(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "第一个问题"},
		{Role: "assistant", Content: "说到一半", Interrupted: true},
		{Role: "user", Content: "第二个问题"},
		{Role: "assistant", Content: "这次完整了"},
		{Role: "user", Content: "第三个问题"},
	}
	if note := interruptedPrefixNote(messages); note != "" {
		t.Fatalf("an older interrupted turn was still announced: %q", note)
	}
}

// A completed answer needs no note at all.
func TestCompletedHistoryHasNoNote(t *testing.T) {
	messages := []Message{
		{Role: "user", Content: "问题"},
		{Role: "assistant", Content: "完整的回答"},
	}
	if note := interruptedPrefixNote(messages); note != "" {
		t.Fatalf("a completed answer was announced as interrupted: %q", note)
	}
	// Tool traffic in between must not hide the interrupted answer.
	toolHistory := []Message{
		{Role: "user", Content: "问题"},
		{Role: "assistant", Content: "先查一下", ToolCalls: []ToolCall{{ID: "c1", Function: FunctionCall{Name: "web_search", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "c1", Content: "结果"},
		{Role: "assistant", Content: "说到一半", Interrupted: true},
	}
	if note := interruptedPrefixNote(toolHistory); note == "" {
		t.Fatal("a trailing interrupted answer after tool traffic was not explained")
	}
}

// The flag itself must never reach a provider: it is not part of any message schema.
func TestInterruptedFlagStaysOutOfTheRequest(t *testing.T) {
	messages := []Message{{Role: "assistant", Content: "half", Interrupted: true}}
	projected := modelVisibleMessages(messages)
	if projected[0].Interrupted {
		t.Fatal("the interrupted flag reached the request")
	}
	if projected[0].Content != "half" {
		t.Fatal("stripping the flag also stripped the text")
	}
}
