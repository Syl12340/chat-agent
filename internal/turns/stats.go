package turns

import (
	"slices"

	"chat-agent/internal/probe"
)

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
	// Fallbacks are the steps that ran on a model other than the one the turn was
	// submitted with, one row per model. Their usage is already inside Usage; these
	// rows exist so a total can be split back into the routes that produced it. Nil
	// on the usual turn where every step ran where it was asked to, which keeps such
	// a record byte-compatible with the format written before this field existed.
	Fallbacks []ModelUsage `json:"fallbacks,omitempty"`
}

// ModelUsage is what one model spent on part of a turn.
type ModelUsage struct {
	Model    string      `json:"model"`
	Steps    int         `json:"steps,omitempty"`
	Usage    probe.Usage `json:"usage"`
	TTFTMS   int64       `json:"ttft_ms,omitempty"`
	DecodeMS int64       `json:"decode_ms,omitempty"`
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
	// Fallback rows are a split of Usage, never an addition to it. A row that
	// cannot be a real model call means the record was corrupted.
	for _, row := range s.Fallbacks {
		if row.Model == "" || row.Steps <= 0 || row.Usage == (probe.Usage{}) || row.DecodeMS < 0 || row.TTFTMS < 0 {
			return false
		}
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

// StepServed is Step plus the route that served the call, so a turn whose steps
// were answered by more than one model can still be attributed correctly.
//
// primary is the model the turn was submitted with; served is the one that
// actually answered this call. A temporary failure can fail a step over to the
// fallback model, and what the fallback billed belongs to the fallback. The usage
// stays in Usage, because the total is what the turn cost, and any step on another
// model is also kept in Fallbacks so that total can be split back into its routes.
// A turn where every step ran where it was asked to records no rows at all.
// A previous checkpoint may still be read while the next step is running.
func (s TurnStats) StepServed(primary, served string, usage probe.Usage, timing probe.CallTiming) TurnStats {
	s = s.Step(usage, timing)
	if primary == "" || served == "" || served == primary {
		return s
	}
	s.Fallbacks = slices.Clone(s.Fallbacks)
	index := -1
	for i := range s.Fallbacks {
		if s.Fallbacks[i].Model == served {
			index = i
			break
		}
	}
	if index < 0 {
		s.Fallbacks = append(s.Fallbacks, ModelUsage{Model: served})
		index = len(s.Fallbacks) - 1
	}
	row := &s.Fallbacks[index]
	row.Steps++
	row.Usage.Add(usage)
	row.DecodeMS += timing.DecodeMS()
	if timing.FirstTokenMS > 0 {
		row.TTFTMS += timing.FirstTokenMS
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
