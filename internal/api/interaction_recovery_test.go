package api

import (
	"chat-agent/internal/channel"
	"chat-agent/internal/media"
	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLongShellPreviewRetainsHandle(t *testing.T) {
	event := turns.ToolEvent{Name: "workspace_shell"}
	out, _ := json.Marshal(map[string]string{"status": "running", "operation_id": "original", "stdout": strings.Repeat("页", 4096)})
	finishToolView(&event, &probe.ToolResult{Output: string(out)}, time.Second)
	if event.Status != "background" || event.OperationID != "original" || len(event.Output) >= len(out) {
		t.Fatal("truncated preview lost the handle")
	}
}

func TestQuestionAndRecoveryUseBatchRoot(t *testing.T) {
	s := qqTestServer(t)
	const id = "batch_test"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.runtime.Create(id, "companion"))
	add := func(rid string) { _, _, err := s.turns.Enqueue(id, rid, rid, "auto"); must(err) }
	begin := func(n int) { _, err := s.turns.Begin(id, n, func(turns.Turn) bool { return true }); must(err) }
	add("root")
	begin(0)
	must(s.turns.Finish(id, "root", "completed", "answer", "", 5, nil))
	messages := []probe.Message{
		{Role: "user", ID: "q", Content: "read", Images: []media.Image{{ID: "original"}}},
		{Role: "assistant", Content: "starting"},
		{Role: "tool", Content: "do not replay"},
		{Role: "user", Origin: "supplement", Content: "page one"},
		{Role: "assistant", Content: "answer"},
		{Role: "user", Content: "other"},
	}
	source := &regeneration{root: "root", anchor: "q"}
	text, ids, err := s.originalQuestion(id, messages, source)
	must(err)
	if text != "read\n\npage one" || len(ids) != 1 || ids[0] != "original" {
		t.Fatalf("wrong input: %q %q", text, ids)
	}
	source.anchor = "different"
	if _, _, err = s.originalQuestion(id, messages, source); err == nil {
		t.Fatal("stale generation accepted")
	}
	add("next")
	add("merged")
	begin(5)
	add("note")
	_, err = s.turns.MarkSupplement(id, "note")
	must(err)
	must(s.turns.Finish(id, "next", "interrupted", "", "", 9, nil))
	items, _, err := s.turns.List(id)
	must(err)
	root, ok := turns.RecoveryRoot(items)
	if !ok || root.ID != "next" {
		t.Fatal("lost merged recovery")
	}
	if _, ok = turns.RecoveryRoot(append(items, turns.Turn{ID: "new", Status: "queued"})); ok {
		t.Fatal("skipped new input")
	}
	_, _, err = s.turns.ResumeCheckpoint(id, "resume", "next", "continue", "", "")
	must(err)
}

func TestTurnCardsPagedIndependently(t *testing.T) {
	s := qqTestServer(t)
	for i := 0; i < 33; i++ {
		tool := s.presentationTool(localTaskScope{SessionID: "chat", RoleID: "companion", RequestID: fmt.Sprintf("root%d", i)})
		_, err := tool.Execute(t.Context(), json.RawMessage(`{"view":{"surface":"strip","fallback":"more","root":{"type":"follow_up_strip","actions":[{"id":"a","label":"A","effect":{"type":"insert_draft","text":"A"}},{"id":"b","label":"B","effect":{"type":"insert_draft","text":"B"}}]}}}`))
		if err != nil {
			t.Fatal(i, err)
		}
	}
	store := s.surfaceStore()
	items, cursor, err := store.turnPage("chat", "companion", "")
	if err != nil || len(items) != 32 || cursor == "" {
		t.Fatal(len(items), cursor, err)
	}
	more, _, err := store.turnPage("chat", "companion", cursor)
	if err != nil || len(more) != 1 {
		t.Fatal(len(more), err)
	}
	if err = store.removeTurns("chat", "companion", []string{more[0].View.TurnID}); err != nil {
		t.Fatal(err)
	}
	_, cursor, err = store.turnPage("chat", "companion", "")
	if err != nil || cursor != "" {
		t.Fatal(cursor, err)
	}
}

func TestUnconfiguredDecisionAndGroupIsolation(t *testing.T) {
	g := channel.NewReplyGate(channel.DefaultGatePolicy(), newDecisionAttentionScorer(nil, "companion"), nil)
	if result := g.Decide(t.Context(), channel.Attention{Scope: "group", Text: "Does anyone know the answer?"}); result.Action != channel.ActionIgnore {
		t.Fatal(result)
	}
	var o oneBotIntegration
	now := time.Now()
	o.recentGroup("a", "event", "hello", now)
	if len(o.recentGroup("b", "other", "message", now)) != 0 || len(o.recentGroup("a", "next", "reply", now)) != 1 || len(o.recentGroup("a", "late", "later", now.Add(time.Hour))) != 0 {
		t.Fatal("group or expiry boundary crossed")
	}
}
