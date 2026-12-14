package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRepeatedToolBatchFinalizes(t *testing.T) {
	var requests, executions atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []any `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		n := requests.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n <= 2 {
			if len(body.Tools) == 0 {
				t.Error("tools unexpectedly unavailable")
			}
			chunk(w, map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call-%d", n), "type": "function", "function": map[string]string{"name": "fixture_action", "arguments": "{}"}}}}, "tool_calls")
			fmt.Fprint(w, "data: [DONE]\n\n")
		} else {
			if len(body.Tools) != 0 {
				t.Error("repeated action did not force a final response")
			}
			answer(w, "已经处理，可以继续聊。")
		}
	}))
	defer srv.Close()
	c := DefaultConfig()
	c.BaseURL, c.APIKey, c.Model = srv.URL, "fixture-key", "fixture-model"
	c.Tools = []Tool{{Name: "fixture_action", Description: "Fixture persistent action.", Parameters: json.RawMessage(`{"type":"object"}`), Execute: func(context.Context, json.RawMessage) (ToolResult, error) {
		executions.Add(1)
		return ToolResult{Output: `{"saved":true}`}, nil
	}}}
	a, err := New(c, NewSession())
	if err != nil {
		t.Fatal(err)
	}
	if err = Run(context.Background(), a, c.Timeout, "帮我处理这件事", nil); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 3 || executions.Load() != 1 {
		t.Fatalf("requests=%d executions=%d", requests.Load(), executions.Load())
	}
}

type sequenceProvider struct {
	calls      []ToolCall
	companions []ToolCall
	next       int
	finalOnly  bool
}

func (p *sequenceProvider) Stream(_ context.Context, req ModelRequest, _ func(Event)) (Message, error) {
	if p.next == len(p.calls) {
		p.finalOnly = !req.HostStep.ToolsAllowed
		return Message{Role: "assistant", Content: "finished"}, nil
	}
	if !req.HostStep.ToolsAllowed {
		return Message{}, fmt.Errorf("tools unavailable before step %d", p.next+1)
	}
	call := p.calls[p.next]
	p.next++
	call.ID = fmt.Sprintf("test-%d", p.next)
	batch := []ToolCall{call}
	if p.next <= len(p.companions) {
		other := p.companions[p.next-1]
		other.ID = fmt.Sprintf("companion-%d", p.next)
		batch = append(batch, other)
	}
	return Message{Role: "assistant", ToolCalls: batch}, nil
}

func TestMixedBatchesDoNotHideStalledTools(t *testing.T) {
	for _, mode := range []string{"live poll", "partial failure"} {
		t.Run(mode, func(t *testing.T) {
			provider := &sequenceProvider{}
			for i := range 5 {
				value := i % 2
				if mode == "partial failure" {
					value = i
				}
				provider.calls = append(provider.calls, ToolCall{Type: "function", Function: FunctionCall{
					Name: "stalled_tool", Arguments: fmt.Sprintf(`{"value":%d}`, value),
				}})
				provider.companions = append(provider.companions, ToolCall{Type: "function", Function: FunctionCall{
					Name: "companion_tool", Arguments: fmt.Sprintf(`{"operation_id":"job-%d"}`, i),
				}})
			}
			cfg := DefaultConfig()
			cfg.Model, cfg.Provider, cfg.DisableBuiltinClock = "fixture", provider, true
			stalled, companion := 0, 0
			pollID := ""
			if mode == "live poll" {
				pollID = "operation_id"
			}
			cfg.Tools = []Tool{
				{Name: "stalled_tool", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"integer"}},"required":["value"],"additionalProperties":false}`),
					Execute: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
						stalled++
						if mode == "partial failure" {
							return ToolResult{}, fmt.Errorf("dependency unavailable")
						}
						return ToolResult{Output: string(raw)}, nil
					}},
				{Name: "companion_tool", PollIDField: pollID, Parameters: json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string"}},"required":["operation_id"],"additionalProperties":false}`),
					Execute: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
						companion++
						if mode == "live poll" {
							return ToolResult{Output: `{"status":"running"}`}, nil
						}
						return ToolResult{Output: string(raw)}, nil
					}},
			}
			session := NewSession()
			agent, err := New(cfg, session)
			if err != nil {
				t.Fatal(err)
			}
			if err := Run(t.Context(), agent, 5*time.Second, "Inspect the fixture", nil); err != nil {
				t.Fatal(err)
			}
			wantCompanion := 5
			if mode == "live poll" {
				wantCompanion = 4
				messages := session.Messages()
				receipt := messages[len(messages)-2]
				if receipt.ToolCallID != "companion-5" || !strings.Contains(receipt.Content, "TOOL_SKIPPED") {
					t.Fatalf("missing skip receipt: %+v", receipt)
				}
			}
			if stalled != 4 || companion != wantCompanion || provider.finalOnly != (mode == "live poll") {
				t.Fatalf("stalled executions=%d companion executions=%d final-only=%v", stalled, companion, provider.finalOnly)
			}
		})
	}
}

func TestLivePollingPreservesFailureStreakAndWorkExpiresBlock(t *testing.T) {
	var history repetitionHistory
	fail := []ToolResult{toolFailure("TOOL_FAILED", "dependency unavailable")}
	pending := []ToolResult{{Value: json.RawMessage(`{"status":"running"}`)}}
	calls := []ToolCall{{Function: FunctionCall{Name: "failing_tool"}}}
	for i := range 4 {
		key := batchDigest([]string{fmt.Sprintf("attempt-%d", i)})
		if stopped := history.add(key, false, calls, fail, []string{""}); stopped != (i == 3) {
			t.Fatalf("unexpected stop after attempt %d: %v", i+1, stopped)
		}
		if stopped := history.add(key, true, calls, pending, []string{"status-job"}); stopped {
			t.Fatal("polling triggered fallback")
		}
	}
	if !history.blockedTool("failing_tool") {
		t.Fatal("polls cleared the failure streak")
	}
	for i := range loopWindow {
		key := batchDigest([]string{fmt.Sprintf("progress-%d", i)})
		history.add(key, false, []ToolCall{{Function: FunctionCall{Name: "another_tool"}}}, []ToolResult{{Output: "ok"}}, []string{""})
	}
	if history.blockedTool("failing_tool") {
		t.Fatal("old tool block survived the work window")
	}
}

func TestLoopGuardKeepsProgressAndStopsRepeatedWork(t *testing.T) {
	for _, tc := range []struct {
		name            string
		tool            string
		args            []string
		handler         func(int, json.RawMessage) (ToolResult, error)
		wantExecutions  int
		wantBoundary    bool
		wantLoopReceipt bool
	}{
		{
			name: "alternating calls", tool: "fixture_tool", args: []string{`{"value":"a"}`, `{"value":"b"}`, `{"value":"a"}`, `{"value":"b"}`, `{"value":"a"}`},
			handler:        func(_ int, raw json.RawMessage) (ToolResult, error) { return ToolResult{Output: string(raw)}, nil },
			wantExecutions: 4, wantBoundary: true, wantLoopReceipt: true,
		},
		{
			name: "alternating with progress", tool: "fixture_tool", args: []string{`{"value":"a"}`, `{"value":"b"}`, `{"value":"a"}`, `{"value":"b"}`, `{"value":"a"}`},
			handler:        func(n int, _ json.RawMessage) (ToolResult, error) { return ToolResult{Output: fmt.Sprint(n)}, nil },
			wantExecutions: 5,
		},
		{
			name: "same failure with revised arguments", tool: "fixture_tool", args: []string{`{"value":"a"}`, `{"value":"b"}`, `{"value":"c"}`, `{"value":"d"}`},
			handler: func(_ int, _ json.RawMessage) (ToolResult, error) {
				return ToolResult{}, fmt.Errorf("dependency unavailable")
			},
			wantExecutions: 4, wantBoundary: true,
		},
		{
			name: "shell status must be fresh", tool: "workspace_shell", args: []string{`{"action":"status","operation_id":"job","workspace":"server"}`, `{"action":"status","operation_id":"job","workspace":"server"}`, `{"action":"status","operation_id":"job","workspace":"server"}`},
			handler: func(n int, _ json.RawMessage) (ToolResult, error) {
				if n < 3 {
					return ToolResult{Output: `{"status":"running"}`}, nil
				}
				return ToolResult{Output: `{"status":"succeeded"}`}, nil
			},
			wantExecutions: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &sequenceProvider{}
			for _, args := range tc.args {
				provider.calls = append(provider.calls, ToolCall{Type: "function", Function: FunctionCall{Name: tc.tool, Arguments: args}})
			}
			cfg := DefaultConfig()
			cfg.Model, cfg.Provider, cfg.Timeout = "fixture", provider, 5*time.Second
			cfg.DisableBuiltinClock = true
			executions := 0
			schema := json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`)
			pollField := ""
			if tc.tool == "workspace_shell" {
				schema = json.RawMessage(`{"type":"object","properties":{"action":{"type":"string"},"operation_id":{"type":"string"},"workspace":{"type":"string"}},"required":["action","operation_id","workspace"],"additionalProperties":false}`)
				pollField = "operation_id"
			}
			cfg.Tools = []Tool{{Name: tc.tool, Parameters: schema, PollIDField: pollField, RequireStatusAction: pollField != "", Execute: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
				executions++
				return tc.handler(executions, raw)
			}}}
			session := NewSession()
			agent, err := New(cfg, session)
			if err != nil {
				t.Fatal(err)
			}
			if err := Run(t.Context(), agent, cfg.Timeout, "run fixture", nil); err != nil {
				t.Fatal(err)
			}
			if executions != tc.wantExecutions || provider.finalOnly != tc.wantBoundary {
				t.Fatalf("executions=%d final boundary=%v", executions, provider.finalOnly)
			}
			if tc.wantLoopReceipt {
				messages := session.Messages()
				receipt := messages[len(messages)-2]
				if receipt.Role != "tool" || !strings.Contains(receipt.Content, "TOOL_LOOP") {
					t.Fatalf("missing loop explanation in tool history: %+v", receipt)
				}
			}
		})
	}
}

func TestParkedStatusSurvivesToolDeadline(t *testing.T) {
	const pending = `{"status":"queued","operation_id":"job"}`
	parent, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tool, stop := context.WithTimeout(parent, 100*time.Millisecond)
	defer stop()
	marked, reads := 0, 0
	ctx := context.WithValue(tool, receiptWaitKey{}, receiptWait{pending, func() bool { return false }})
	ctx = context.WithValue(ctx, monitorKey{}, receiptMonitor{parent: parent, point: Checkpoint{PendingOperationID: "job"}, mark: func(p Checkpoint) { marked++ }, park: func(c context.Context, p Checkpoint, watch func(context.Context) error) error { return watch(c) }})
	got, err := AwaitReceipt(ctx, func(c context.Context) (string, error) {
		if c.Err() != nil {
			return "", c.Err()
		}
		reads++
		if reads < 3 {
			return pending, nil
		}
		return `{"status":"succeeded","operation_id":"job"}`, nil
	})
	if err != nil || marked != 1 || reads != 3 || !strings.Contains(got, "succeeded") {
		t.Fatalf("mark %d reads %d: %v", marked, reads, err)
	}
}

func TestReceiptWaitWakesOnProgress(t *testing.T) {
	const running = `{"status":"running","stdout_bytes":8}`
	ctx := context.WithValue(t.Context(), receiptWaitKey{}, receiptWait{previous: running, wake: func() bool { return false }})
	reads := 0
	next, err := AwaitReceipt(ctx, func(check context.Context) (string, error) {
		reads++
		if reads == 1 {
			return running, nil
		}
		if _, ok := check.Deadline(); !ok {
			t.Fatal("repeat status read is unbounded")
		}
		return `{"status":"running","stdout_bytes":12}`, nil
	})
	if err != nil || reads != 2 || !strings.Contains(next, "12") {
		t.Fatalf("reads=%d result=%s err=%v", reads, next, err)
	}
}

func TestContinuousAgentParksOnlyMatchingReceipt(t *testing.T) {
	call := ToolCall{Type: "function", Function: FunctionCall{Name: "job_status", Arguments: `{"operation_id":"task"}`}}
	provider := &sequenceProvider{calls: []ToolCall{call, call}}
	cfg := DefaultConfig()
	cfg.Provider, cfg.Model, cfg.ContinuousRun = provider, "fixture", true
	reads, parked := 0, 0
	cfg.ParkReceipt = func(c context.Context, p Checkpoint, f func(context.Context) error) error {
		if p.PendingOperationID != "task" || p.State != CheckpointWaiting || provider.next != 2 {
			t.Fatalf("wrong continuation %+v", p)
		}
		parked++
		return f(c)
	}
	cfg.Tools = []Tool{{Name: "job_status", PollIDField: "operation_id", Timeout: 300 * time.Millisecond, Parameters: json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string"}},"required":["operation_id"],"additionalProperties":false}`),
		Execute: func(c context.Context, raw json.RawMessage) (ToolResult, error) {
			v, e := AwaitReceipt(c, func(c context.Context) (string, error) {
				reads++
				if reads < 3 {
					return `{"operation_id":"task","status":"running"}`, nil
				}
				return `{"operation_id":"task","status":"succeeded"}`, nil
			})
			return ToolResult{Output: v}, e
		}}}
	agent, err := New(cfg, NewSession())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	if err := Run(ctx, agent, cfg.Timeout, "wait", nil); err != nil || parked != 1 || reads != 3 || provider.finalOnly {
		t.Fatalf("reads=%d parks=%d final=%v err=%v", reads, parked, provider.finalOnly, err)
	}
}

type receiptSequence struct {
	sequenceProvider
	changed bool
}

func (p *receiptSequence) Stream(ctx context.Context, req ModelRequest, send func(Event)) (Message, error) {
	for _, m := range req.Messages {
		if m.Source == "runtime-context" && strings.Contains(m.Content, `"job_status_changed":{"tool":"job_status","operation_id":"task_b","status":"succeeded"`) {
			p.changed = true
		}
	}
	return p.sequenceProvider.Stream(ctx, req, send)
}

func TestWaitAnyReceipt(t *testing.T) {
	a := ToolCall{Type: "function", Function: FunctionCall{Name: "job_status", Arguments: `{"operation_id":"task_a"}`}}
	b := ToolCall{Type: "function", Function: FunctionCall{Name: "job_status", Arguments: `{"operation_id":"task_b"}`}}
	for name, seq := range map[string]sequenceProvider{
		"alternating": {calls: []ToolCall{a, b, a}},
		"same step":   {calls: []ToolCall{a, a}, companions: []ToolCall{b, b}},
	} {
		t.Run(name, func(t *testing.T) {
			provider := &receiptSequence{sequenceProvider: seq}
			cfg := DefaultConfig()
			cfg.Provider, cfg.Model, cfg.ContinuousRun = provider, "fixture", true
			var parked atomic.Bool
			cfg.ParkReceipt = func(c context.Context, p Checkpoint, watch func(context.Context) error) error {
				if !parked.CompareAndSwap(false, true) || provider.next != len(seq.calls) || p.State != CheckpointWaiting || p.PendingOperationID != "task_a" || len(p.PendingOperations) != 2 || p.PendingOperations[1].OperationID != "task_b" {
					t.Fatalf("wrong wait %+v", p)
				}
				return watch(c)
			}
			cfg.Tools = []Tool{{Name: "job_status", PollIDField: "operation_id", Timeout: 250 * time.Millisecond, Parameters: json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string"}},"required":["operation_id"],"additionalProperties":false}`),
				Execute: func(c context.Context, raw json.RawMessage) (ToolResult, error) {
					var args struct {
						ID string `json:"operation_id"`
					}
					if err := json.Unmarshal(raw, &args); err != nil {
						return ToolResult{}, err
					}
					value, err := AwaitReceipt(c, func(ctx context.Context) (string, error) {
						if parked.Load() {
							if args.ID == "task_a" {
								<-ctx.Done()
								return "", ctx.Err()
							}
							return `{"operation_id":"task_b","status":"succeeded"}`, nil
						}
						return fmt.Sprintf(`{"operation_id":%q,"status":"running"}`, args.ID), nil
					})
					return ToolResult{Output: value}, err
				}}}
			agent, err := New(cfg, NewSession())
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := Run(ctx, agent, cfg.Timeout, "wait", nil); err != nil || !parked.Load() || !provider.changed || provider.finalOnly {
				t.Fatalf("parked=%v changed=%v final=%v err=%v", parked.Load(), provider.changed, provider.finalOnly, err)
			}
		})
	}
}

func TestContinuousRunOutlivesStepBudget(t *testing.T) {
	provider := &sequenceProvider{}
	for _, arg := range []string{`{"value":"one"}`, `{"value":"two"}`, `{"value":"three"}`} {
		provider.calls = append(provider.calls, ToolCall{Type: "function", Function: FunctionCall{Name: "work", Arguments: arg}})
	}
	cfg := DefaultConfig()
	cfg.Provider, cfg.Model, cfg.ContinuousRun, cfg.Timeout = provider, "fixture", true, 180*time.Millisecond
	cfg.Tools = []Tool{{Name: "work", Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"],"additionalProperties":false}`), Execute: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
		select {
		case <-ctx.Done():
			return ToolResult{}, ctx.Err()
		case <-time.After(80 * time.Millisecond):
			return ToolResult{Output: string(raw)}, nil
		}
	}}}
	sess := NewSession()
	agent, err := New(cfg, sess)
	if err != nil {
		t.Fatal(err)
	}
	if err := Run(t.Context(), agent, cfg.Timeout, "continue", nil); err != nil {
		t.Fatal(err)
	}
	messages := sess.Messages()
	if provider.next != 3 || messages[len(messages)-1].Content != "finished" {
		t.Fatal("long run did not finish")
	}
}
