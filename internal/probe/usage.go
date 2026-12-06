package probe

import "encoding/json"

// Usage is what one model call cost, as the provider reported it.
//
// The counts are disjoint: InputTokens is the uncached input only, and the cache
// counts stand on their own. That split is the whole point - "how much of this was
// already known" is the question a person asks when two similar turns cost
// differently, and folding the cache into one prompt total cannot answer it.
//
// Providers disagree about which total they report. One gives a prompt count that
// already includes the cached part, another separates them. parseUsage subtracts
// where it has to, so this shape means the same thing whatever the upstream
// spelling was.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// TotalTokens is the sum of everything billed, as the provider reported it when
	// it reported one at all.
	TotalTokens      int `json:"total_tokens,omitempty"`
	CacheReadTokens  int `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	// ReasoningTokens is part of OutputTokens, not an addition to it.
	ReasoningTokens int `json:"reasoning_tokens,omitempty"`
}

// BillableInput is everything sent as prompt, cached or not.
func (u Usage) BillableInput() int {
	return u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// CacheHitPercent is the share of the prompt that came from cache, or nil when
// there was no prompt to speak of. It is nil rather than zero because "no cache"
// and "no prompt" are different facts.
//
// The denominator is the prompt side only: folding output into it would make the
// number drop as a reply gets longer, which says nothing about the cache.
func (u Usage) CacheHitPercent() *float64 {
	billed := u.BillableInput()
	if billed <= 0 {
		return nil
	}
	share := float64(u.CacheReadTokens) / float64(billed) * 100
	return &share
}

func (u Usage) isZero() bool {
	return u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 &&
		u.CacheWriteTokens == 0 && u.ReasoningTokens == 0 && u.TotalTokens == 0
}

// Add folds one call into a running total. A turn with tool calls has several, so
// a caller must accumulate rather than overwrite.
func (u *Usage) Add(other Usage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.CacheReadTokens += other.CacheReadTokens
	u.CacheWriteTokens += other.CacheWriteTokens
	u.ReasoningTokens += other.ReasoningTokens
	u.TotalTokens += other.TotalTokens
}

// Sub removes one part from a running total. It exists so a total accumulated
// across several models can be split back into the route that produced each part.
//
// A part that claims more than the total is inconsistent input, so the result
// clamps at zero instead of reporting a negative cost that never happened.
func (u *Usage) Sub(other Usage) {
	u.InputTokens = max(0, u.InputTokens-other.InputTokens)
	u.OutputTokens = max(0, u.OutputTokens-other.OutputTokens)
	u.CacheReadTokens = max(0, u.CacheReadTokens-other.CacheReadTokens)
	u.CacheWriteTokens = max(0, u.CacheWriteTokens-other.CacheWriteTokens)
	u.ReasoningTokens = max(0, u.ReasoningTokens-other.ReasoningTokens)
	u.TotalTokens = max(0, u.TotalTokens-other.TotalTokens)
}

// CallTiming is when one model call started, produced its first token, and
// finished.
//
// Throughput is output divided by the time actually spent generating, which is the
// gap from the first token to the last. Measuring from the start of the request
// would mix in the time spent waiting for the model to think, and a slow first
// token would look like a slow generator.
type CallTiming struct {
	// StartedAt and DoneAt are elapsed milliseconds since the call began; FirstToken
	// is zero when the call produced no token at all.
	FirstTokenMS int64 `json:"first_token_ms,omitempty"`
	DoneMS       int64 `json:"done_ms"`
}

// DecodeMS is the time spent producing output.
func (t CallTiming) DecodeMS() int64 {
	if t.FirstTokenMS <= 0 || t.DoneMS <= t.FirstTokenMS {
		return 0
	}
	return t.DoneMS - t.FirstTokenMS
}

// TokensPerSecond is the output rate over the generating window, or nil when the
// call was too short or produced too little to measure. Guessing a number here
// would put a made-up figure next to a measured one.
func (t CallTiming) TokensPerSecond(outputTokens int) *float64 {
	decode := t.DecodeMS()
	if decode <= 0 || outputTokens <= 0 {
		return nil
	}
	rate := float64(outputTokens) / (float64(decode) / 1000)
	return &rate
}

// parseUsage reads the usage block of one stream chunk and converts it to the
// disjoint shape.
//
// Three spellings are in use for the cached part: OpenAI nests it in
// prompt_tokens_details.cached_tokens, DeepSeek reports prompt_cache_hit_tokens,
// and the Anthropic-shaped wire carries cache_read_input_tokens. All three describe
// the same measurement, so all three are accepted rather than picking one provider
// and reporting zero for the others.
func parseUsage(raw json.RawMessage) (Usage, bool) {
	if len(raw) == 0 {
		return Usage{}, false
	}
	var wire struct {
		PromptTokens          int `json:"prompt_tokens"`
		InputTokens           int `json:"input_tokens"`
		CompletionTokens      int `json:"completion_tokens"`
		OutputTokens          int `json:"output_tokens"`
		TotalTokens           int `json:"total_tokens"`
		PromptCacheHitTokens  int `json:"prompt_cache_hit_tokens"`
		CacheReadInputTokens  int `json:"cache_read_input_tokens"`
		CacheCreationInput    int `json:"cache_creation_input_tokens"`
		PromptTokensDetails   struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionTokensDetails struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	}
	if json.Unmarshal(raw, &wire) != nil {
		return Usage{}, false
	}
	cached := wire.PromptTokensDetails.CachedTokens
	if cached == 0 {
		cached = wire.PromptCacheHitTokens
	}
	if cached == 0 {
		cached = wire.CacheReadInputTokens
	}
	prompt := wire.PromptTokens
	if prompt == 0 {
		// The Anthropic-shaped wire reports input_tokens as the uncached part alone
		// and carries the cached part separately, so the total is the sum.
		prompt = wire.InputTokens
		if prompt > 0 || cached > 0 || wire.CacheCreationInput > 0 {
			prompt = wire.InputTokens + cached + wire.CacheCreationInput
		}
	}
	output := wire.CompletionTokens
	if output == 0 {
		output = wire.OutputTokens
	}
	usage := Usage{
		OutputTokens:     output,
		CacheReadTokens:  cached,
		CacheWriteTokens: wire.CacheCreationInput,
		ReasoningTokens:  wire.CompletionTokensDetails.ReasoningTokens,
		TotalTokens:      wire.TotalTokens,
	}
	// The prompt count a provider reports normally includes the cached part, so the
	// uncached input is the difference. Subtracting is what makes the one shape mean
	// the same thing across providers.
	usage.InputTokens = prompt - cached - wire.CacheCreationInput
	if usage.InputTokens < 0 {
		usage.InputTokens = 0
	}
	if usage.ReasoningTokens > usage.OutputTokens {
		usage.ReasoningTokens = usage.OutputTokens
	}
	if usage.isZero() {
		return Usage{}, false
	}
	if usage.TotalTokens == 0 {
		usage.TotalTokens = usage.BillableInput() + usage.OutputTokens
	}
	return usage, true
}
