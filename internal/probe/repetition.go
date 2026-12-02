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
	failure          [32]byte
	waiting          bool
}

type repetitionHistory struct {
	batches []batchObservation
	polls   []string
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
			if item.waiting || item != h.batches[end-2*period+i] {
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

func (h *repetitionHistory) add(request [32]byte, calls []ToolCall, results []ToolResult, polls []string) bool {
	outcomes := make([]string, len(results))
	failures := make([]string, 0, len(results))
	waiting := false
	for i, result := range results {
		outcomes[i] = result.Output
		if result.Error != "" {
			outcomes[i] = result.Code + "\x00" + result.Error
			failures = append(failures, calls[i].Function.Name+"\x00"+outcomes[i])
		}
		waiting = waiting || polls[i] != "" && pollPending(result)
	}
	if len(h.batches) == loopWindow {
		h.batches = h.batches[1:]
	}
	item := batchObservation{request: request, outcome: batchDigest(outcomes), waiting: waiting}
	if len(failures) == len(results) {
		item.failure = batchDigest(failures)
	}
	h.batches = append(h.batches, item)
	// Varying the arguments is useful when it changes a failure. Stop only
	// when the entire batch has produced identical failures four steps in a row.
	const repeatedFailureLimit = 4
	if len(failures) != len(results) || len(h.batches) < repeatedFailureLimit {
		return false
	}
	for _, earlier := range h.batches[len(h.batches)-repeatedFailureLimit:] {
		if earlier.failure != item.failure {
			return false
		}
	}
	return true
}

// These tools observe an existing job. Offsets change the page being viewed
// but still count towards a single job's polling rate.
func pollKey(name string, args any) string {
	fields, _ := args.(map[string]any)
	id, _ := fields["operation_id"].(string)
	switch name {
	case "workspace_shell", "web_script":
		if fields["action"] != "status" {
			return ""
		}
	case "local_job_status":
	case "image_status":
		id, _ = fields["job_id"].(string)
	default:
		return ""
	}
	if id == "" {
		return ""
	}
	return name + "\x00" + id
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
