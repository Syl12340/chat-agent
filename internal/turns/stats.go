package turns

import "chat-agent/internal/probe"

// TurnStats is what one turn cost and how fast it ran, accumulated as each of its
// model calls finishes.
//
// It holds measurements only: the provider says what was billed and the clock says
// how long generating took. Rate and cache share are derived at the edge, because a
// stored ratio goes stale the moment another step adds to its inputs.
type TurnStats struct {
	Usage              probe.Usage `json:"usage"`
	LatestPromptTokens int         `json:"latest_prompt_tokens,omitempty"`
	ContextWindow      int         `json:"context_window,omitempty"`
	// Steps is how many model calls the turn made. A turn with tool calls makes
	// several, and that number is what makes "this took five steps" checkable.
	Steps int `json:"steps,omitempty"`
	// DecodeMS is the time spent producing output, summed over steps. It excludes
	// the wait before the first token, so it measures the generator rather than the
	// queue.
	DecodeMS int64 `json:"decode_ms,omitempty"`
	// TTFTMS is the summed time from request to first token, summed over steps.
	TTFTMS int64 `json:"ttft_ms,omitempty"`
}

func (s TurnStats) isZero() bool {
	return s.Usage == (probe.Usage{}) && s.Steps == 0 && s.DecodeMS == 0 && s.TTFTMS == 0 && s.LatestPromptTokens == 0 && s.ContextWindow == 0
}

// validTurnStats rejects counts a clock or a provider could not have produced.
// Negative tokens or timings mean the record was corrupted, not that the turn was
// unusual.
func validTurnStats(s TurnStats) bool {
	usage := s.Usage
	if usage.InputTokens < 0 || usage.OutputTokens < 0 || usage.TotalTokens < 0 ||
		usage.CacheReadTokens < 0 || usage.CacheWriteTokens < 0 || usage.ReasoningTokens < 0 {
		return false
	}
	if s.Steps < 0 || s.DecodeMS < 0 || s.TTFTMS < 0 || s.LatestPromptTokens < 0 || s.ContextWindow < 0 {
		return false
	}
	// Tokens and steps travel together: a step that reported no tokens is possible,
	// but statistics with steps and no usage at all means one of the two was lost.
	if s.Steps > 0 && usage == (probe.Usage{}) {
		return false
	}
	return true
}

// Step folds one finished model call into the running total.
func (s TurnStats) Step(usage probe.Usage, timing probe.CallTiming) TurnStats {
	s.Usage.Add(usage)
	s.LatestPromptTokens = usage.BillableInput()
	s.Steps++
	s.DecodeMS += timing.DecodeMS()
	if timing.FirstTokenMS > 0 {
		s.TTFTMS += timing.FirstTokenMS
	}
	return s
}

// TokensPerSecond is the turn's output rate over the time it spent generating, or
// nil when the turn is too small to measure. It is nil rather than zero because a
// rate that could not be measured is not the same as a rate of zero.
func (s TurnStats) TokensPerSecond() *float64 {
	if s.DecodeMS <= 0 || s.Usage.OutputTokens <= 0 {
		return nil
	}
	rate := float64(s.Usage.OutputTokens) / (float64(s.DecodeMS) / 1000)
	return &rate
}

// AverageTTFTMS is the mean wait before the first token across steps.
func (s TurnStats) AverageTTFTMS() *int64 {
	if s.Steps <= 0 || s.TTFTMS <= 0 {
		return nil
	}
	average := s.TTFTMS / int64(s.Steps)
	return &average
}
