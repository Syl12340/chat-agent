package turns

import (
	"encoding/json"
	"testing"

	"chat-agent/internal/probe"
)

// A turn reports what its calls cost, and the sum has to survive the ledger or the
// number a person sees afterwards is not the one the provider reported.
func TestTurnStatsAccumulateAndPersist(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const session = "stats_session"
	if err := store.Reset(session); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Enqueue(session, "stats-turn", "整理课件", "auto"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Begin(session, 0, func(Turn) bool { return true }); err != nil {
		t.Fatal(err)
	}
	stats := TurnStats{}
	// Two model calls: the first waited, the second did not.
	stats = stats.Step(probe.Usage{InputTokens: 100, OutputTokens: 20, CacheReadTokens: 900}, probe.CallTiming{FirstTokenMS: 1200, DoneMS: 2200})
	stats = stats.Step(probe.Usage{InputTokens: 30, OutputTokens: 10, CacheReadTokens: 970}, probe.CallTiming{FirstTokenMS: 300, DoneMS: 1300})
	if stats.LatestPromptTokens != 1000 {
		t.Fatalf("latest prompt = %d, want 1000 from the second request", stats.LatestPromptTokens)
	}
	if stats.Steps != 2 {
		t.Fatalf("steps = %d, want 2", stats.Steps)
	}
	if stats.Usage.InputTokens != 130 || stats.Usage.OutputTokens != 30 || stats.Usage.CacheReadTokens != 1870 {
		t.Fatalf("accumulated usage = %+v", stats.Usage)
	}
	// Decode time excludes the wait before the first token: 1000ms + 1000ms.
	if stats.DecodeMS != 2000 {
		t.Fatalf("decode = %d, want 2000", stats.DecodeMS)
	}
	rate := stats.TokensPerSecond()
	if rate == nil || *rate < 14.9 || *rate > 15.1 {
		t.Fatalf("rate = %v, want 15 tok/s (30 tokens over 2s)", rate)
	}
	if avg := stats.AverageTTFTMS(); avg == nil || *avg != 750 {
		t.Fatalf("average ttft = %v, want 750 ((1200+300)/2)", avg)
	}

	if err := store.FinishWithReasoning(session, "stats-turn", "completed", "好了", "", "", 3, stats, nil); err != nil {
		t.Fatal(err)
	}
	items, _, err := store.List(session)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("want one turn, got %d", len(items))
	}
	got := items[0].Stats
	if got != stats {
		t.Fatalf("statistics changed across the ledger:\n got %+v\nwant %+v", got, stats)
	}
}

// The reader refuses a ledger that disagrees with its own version, which is how a
// silently dropped field would otherwise go unnoticed.
func TestLedgerRefusesStatisticsBelowV6(t *testing.T) {
	st := state{Version: 5, SessionID: "stats_session", Items: []record{{
		Turn: Turn{
			ID: "stats-turn", Sequence: 1, Content: "x", Mode: "auto", Status: "completed",
			StartIndex: 0, EndIndex: 1,
			Stats: TurnStats{Usage: probe.Usage{InputTokens: 1, OutputTokens: 1}, Steps: 1},
		},
		Digest: zerosDigest(),
	}}}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := decodeState("stats_session", raw); err == nil {
		t.Fatal("a v5 ledger carrying v6 statistics must be refused")
	}
}

// Statistics that could not have been produced are damage, not an unusual turn.
func TestValidTurnStatsRejectsImpossibleValues(t *testing.T) {
	if validTurnStats(TurnStats{}) {
		// The zero value is valid: a turn that reported nothing.
	} else {
		t.Fatal("a turn without measurements is valid")
	}
	if validTurnStats(TurnStats{Usage: probe.Usage{InputTokens: -1}}) {
		t.Fatal("negative tokens must be refused")
	}
	if validTurnStats(TurnStats{Steps: 3}) {
		t.Fatal("steps without any usage means one of the two was lost")
	}
	if !validTurnStats(TurnStats{Usage: probe.Usage{OutputTokens: 5}, Steps: 1}) {
		t.Fatal("a step that reported output is valid")
	}
}

func zerosDigest() string {
	digest := ""
	for i := 0; i < 64; i++ {
		digest += "0"
	}
	return digest
}
