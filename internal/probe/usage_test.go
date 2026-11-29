package probe

import "testing"

// Providers disagree about which total they report. Both spellings have to arrive
// as the same disjoint shape, or the number means something different depending on
// which model happened to answer.
func TestParseUsageConvertsFoldedPromptTotals(t *testing.T) {
	// OpenAI shape: prompt_tokens already includes the cached part.
	usage, ok := parseUsage([]byte(`{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":800}}`))
	if !ok {
		t.Fatal("an OpenAI usage block should parse")
	}
	if usage.CacheReadTokens != 800 {
		t.Fatalf("cache read = %d, want 800", usage.CacheReadTokens)
	}
	// The point of the conversion: input is the uncached part, so the three prompt
	// buckets add back up to what was sent.
	if usage.InputTokens != 200 {
		t.Fatalf("uncached input = %d, want 200 (1000 prompt - 800 cached)", usage.InputTokens)
	}
	if usage.BillableInput() != 1000 {
		t.Fatalf("billable input = %d, want the original 1000", usage.BillableInput())
	}
	if usage.OutputTokens != 200 {
		t.Fatalf("output = %d", usage.OutputTokens)
	}
}

func TestParseUsageAcceptsDeepSeekAndAnthropicSpellings(t *testing.T) {
	deepseek, ok := parseUsage([]byte(`{"prompt_tokens":500,"completion_tokens":50,"prompt_cache_hit_tokens":400}`))
	if !ok || deepseek.CacheReadTokens != 400 || deepseek.InputTokens != 100 {
		t.Fatalf("deepseek spelling = %+v ok=%v", deepseek, ok)
	}
	// The Anthropic-shaped wire reports the uncached part directly and the cached
	// part separately, so nothing has to be subtracted.
	anthropic, ok := parseUsage([]byte(`{"input_tokens":100,"output_tokens":50,"cache_read_input_tokens":400,"cache_creation_input_tokens":20}`))
	if !ok {
		t.Fatal("the anthropic spelling should parse")
	}
	if anthropic.InputTokens != 100 || anthropic.CacheReadTokens != 400 || anthropic.CacheWriteTokens != 20 {
		t.Fatalf("anthropic spelling = %+v", anthropic)
	}
}

func TestParseUsageIgnoresEmptyBlocks(t *testing.T) {
	for _, raw := range []string{``, `null`, `{}`, `{"prompt_tokens":0,"completion_tokens":0}`} {
		if usage, ok := parseUsage([]byte(raw)); ok {
			t.Fatalf("%q should not be a measurement, got %+v", raw, usage)
		}
	}
}

// A provider that reports a cached count larger than its prompt total is
// inconsistent; the conversion must not produce negative input.
func TestParseUsageNeverReportsNegativeInput(t *testing.T) {
	usage, ok := parseUsage([]byte(`{"prompt_tokens":10,"completion_tokens":5,"prompt_cache_hit_tokens":99}`))
	if !ok {
		t.Fatal("expected a measurement")
	}
	if usage.InputTokens < 0 {
		t.Fatalf("uncached input = %d, must never be negative", usage.InputTokens)
	}
}

// The cache share is over the prompt side only. Folding output in would make the
// number fall as a reply got longer, which says nothing about the cache.
func TestCacheHitPercentUsesPromptSideOnly(t *testing.T) {
	usage := Usage{InputTokens: 100, OutputTokens: 900, CacheReadTokens: 900}
	share := usage.CacheHitPercent()
	if share == nil {
		t.Fatal("expected a share")
	}
	if *share < 89.9 || *share > 90.1 {
		t.Fatalf("cache share = %.2f, want 90 (900 of 1000 prompt, output excluded)", *share)
	}
	empty := Usage{}
	if empty.CacheHitPercent() != nil {
		t.Fatal("no prompt means no share, not a zero share")
	}
}

// A turn with tool calls makes several model calls; the total must be their sum.
func TestUsageAccumulatesAcrossSteps(t *testing.T) {
	total := Usage{}
	total.Add(Usage{InputTokens: 100, OutputTokens: 10, CacheReadTokens: 50})
	total.Add(Usage{InputTokens: 20, OutputTokens: 5, CacheReadTokens: 180})
	if total.InputTokens != 120 || total.OutputTokens != 15 || total.CacheReadTokens != 230 {
		t.Fatalf("accumulated usage = %+v", total)
	}
}

// Throughput is measured over the generating window. Measuring from the start of
// the request would let a slow first token look like a slow generator.
func TestTokensPerSecondUsesTheGeneratingWindow(t *testing.T) {
	timing := CallTiming{FirstTokenMS: 2000, DoneMS: 4000}
	if timing.DecodeMS() != 2000 {
		t.Fatalf("decode = %d, want 2000", timing.DecodeMS())
	}
	rate := timing.TokensPerSecond(100)
	if rate == nil || *rate < 49.9 || *rate > 50.1 {
		t.Fatalf("rate = %v, want 50 tok/s (100 tokens over 2s)", rate)
	}
	// A call with no measurable window reports nothing rather than a fabricated rate.
	for _, empty := range []CallTiming{{}, {FirstTokenMS: 100, DoneMS: 100}, {DoneMS: 500}} {
		if empty.TokensPerSecond(10) != nil {
			t.Fatalf("%+v should not yield a rate", empty)
		}
	}
	if timing.TokensPerSecond(0) != nil {
		t.Fatal("no output means no throughput")
	}
}
