package probe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"
)

const loopWindow = 12

type batchObservation struct {
	request, outcome [32]byte
}

type failureStreak struct {
	signature [32]byte
	count     int
}

type repetitionHistory struct {
	batches   []batchObservation
	polls     []string
	failures  map[string]failureStreak
	blocked   map[string]int
	workSteps int
}

func batchDigest(values []string) [32]byte {
	data, _ := json.Marshal(values)
	return sha256.Sum256(data)
}

// Detect periods of two to six after two complete cycles with the same
// requests and results. A moving result breaks the pattern even if its
// arguments stay fixed.
func (h *repetitionHistory) repeats(next [32]byte) bool {
	for period := 2; period*2 <= len(h.batches); period++ {
		end := len(h.batches)
		recent := h.batches[end-period:]
		if recent[0].request != next {
			continue
		}
		matched := true
		for i, item := range recent {
			if item != h.batches[end-2*period+i] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func loopBatchKey(signatures, polls []string) (key [32]byte, onlyPolls bool) {
	var ordinary []string
	for i, signature := range signatures {
		if polls[i] == "" {
			ordinary = append(ordinary, signature)
		}
	}
	if len(ordinary) == 0 {
		return batchDigest(signatures), true
	}
	return batchDigest(ordinary), false
}

func (h *repetitionHistory) add(request [32]byte, onlyPolls bool, calls []ToolCall, results []ToolResult, polls []string) bool {
	outcomes := make([]string, 0, len(results))
	failures := make(map[string][]string)
	successes := make(map[string]bool)
	waiting := false
	allBlocked := true
	for i, result := range results {
		outcome := result.Output
		if result.Error != "" {
			outcome = result.Code + "\x00" + result.Error
		}
		if polls[i] != "" {
			waiting = waiting || pollPending(result)
			if onlyPolls {
				outcomes = append(outcomes, outcome)
			}
			allBlocked = false
			continue
		}
		outcomes = append(outcomes, outcome)
		name := calls[i].Function.Name
		if result.Error == "" {
			successes[name] = true
		} else {
			failures[name] = append(failures[name], outcome)
		}
	}

	// Waiting for an existing job is neutral. It must not break the streak
	// of another tool's failures or consume a slot in the cycle window.
	if onlyPolls && waiting {
		return false
	}
	if len(h.batches) == loopWindow {
		h.batches = h.batches[1:]
	}
	h.batches = append(h.batches, batchObservation{request: request, outcome: batchDigest(outcomes)})
	if !onlyPolls {
		h.workSteps++
		for name, expiry := range h.blocked {
			if expiry <= h.workSteps {
				delete(h.blocked, name)
			}
		}
	}

	next := make(map[string]failureStreak, len(failures))
	for name, failures := range failures {
		if successes[name] || h.blockedTool(name) {
			continue
		}
		signature := batchDigest(failures)
		streak := h.failures[name]
		if streak.signature != signature {
			streak = failureStreak{signature: signature}
		}
		streak.count++
		next[name] = streak
		if streak.count == 4 {
			if h.blocked == nil {
				h.blocked = make(map[string]int)
			}
			h.blocked[name] = h.workSteps + loopWindow
		}
	}
	h.failures = next
	for i, call := range calls {
		if results[i].Error == "" || !h.blockedTool(call.Function.Name) {
			allBlocked = false
			break
		}
	}
	return allBlocked
}

func (h *repetitionHistory) blockedTool(name string) bool {
	return h.blocked[name] > h.workSteps
}

// These tools observe an existing job. Offsets change the page being viewed
// but still count towards a single job's polling rate.
func pollKey(tool Tool, args any) string {
	fields, _ := args.(map[string]any)
	action, _ := fields["action"].(string)
	if tool.PollIDField == "" || tool.RequireStatusAction && action != "status" {
		return ""
	}
	id, _ := fields[tool.PollIDField].(string)
	if id == "" {
		return ""
	}
	return tool.Name + "\x00" + id
}

func pollPending(result ToolResult) bool {
	if result.Error != "" {
		return false
	}
	var state struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(result.Value, &state) != nil {
		return false
	}
	switch state.Status {
	case "queued", "pending", "running", "cancel_requested":
		return true
	}
	return false
}

type receiptWaitKey struct{}
type receiptWait struct {
	previous string
	wake     func() bool
}

// AwaitReceipt is only for idempotent, scoped status reads. The caller must
// never pass a generic dispatcher: a query cannot start, cancel or feed a job.
func AwaitReceipt(ctx context.Context, read func(context.Context) (string, error)) (string, error) {
	wait, enabled := ctx.Value(receiptWaitKey{}).(receiptWait)
	until := time.Now().Add(20 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(until.Add(2*time.Second)) {
		until = deadline.Add(-2 * time.Second)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !enabled {
		value, err := read(ctx)
		if m, ok := ctx.Value(monitorKey{}).(receiptMonitor); ok && m.capture != nil && err == nil {
			m.capture(m, value, read)
		}
		return value, err
	}
	// Waiting is optional. A slow refresh near the tool deadline must not
	// lose the last confirmed receipt or cancel the underlying operation.
	value, err := read(ctx)
	if err != nil {
		return value, err
	}
	if monitor, ok := ctx.Value(monitorKey{}).(receiptMonitor); ok && monitor.parent != nil {
		if !sameReceiptForWait(wait.previous, value) {
			return value, nil
		}
		return monitor.observe(value, wait.wake, read)
	}
	if value != wait.previous {
		return value, nil
	}
	poll, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	delay := 350 * time.Millisecond
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if wait.wake() || time.Now().Add(delay).After(until) {
			return value, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
		if wait.wake() || poll.Err() != nil {
			return value, ctx.Err()
		}
		next, err := read(poll)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil && poll.Err() != nil {
			return value, nil
		}
		if err != nil || next != value {
			return next, err
		}
		delay = min(1500*time.Millisecond, 2*delay)
	}
}

func (h *repetitionHistory) pacePoll(ctx context.Context, key string) error {
	count := 0
	for _, previous := range h.polls {
		if previous == key {
			count++
		}
	}
	if len(h.polls) == loopWindow {
		h.polls = h.polls[1:]
	}
	h.polls = append(h.polls, key)
	if count == 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(250 * time.Millisecond << min(count-1, 4))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
