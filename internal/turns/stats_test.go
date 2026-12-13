package turns

import (
	"encoding/json"
	"reflect"
	"strings"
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
	if !reflect.DeepEqual(got, stats) {
		t.Fatalf("statistics changed across the ledger:\n got %+v\nwant %+v", got, stats)
	}
}

// A step answered by the fallback model is billed by the fallback model. Its usage
// stays in the turn total and is also kept as a row, so the total can be split back
// into the routes that produced it.
func TestTurnStatsKeepFallbackInsideTheTotal(t *testing.T) {
	primary := probe.Usage{InputTokens: 100, OutputTokens: 20}
	fallback := probe.Usage{InputTokens: 40, OutputTokens: 5}
	stats := TurnStats{}
	stats = stats.StepServed("ecnu-max", "ecnu-max", primary, probe.CallTiming{FirstTokenMS: 500, DoneMS: 1500})
	stats = stats.StepServed("ecnu-max", "ecnu-lite", fallback, probe.CallTiming{FirstTokenMS: 200, DoneMS: 900})
	// A later step can go back to the main route; the split must not double count it.
	stats = stats.StepServed("ecnu-max", "ecnu-max", primary, probe.CallTiming{FirstTokenMS: 400, DoneMS: 1200})

	if stats.Steps != 3 || stats.Usage.InputTokens != 240 || stats.Usage.OutputTokens != 45 {
		t.Fatalf("total = %+v over %d steps, want every step counted once", stats.Usage, stats.Steps)
	}
	if len(stats.Fallbacks) != 1 {
		t.Fatalf("fallbacks = %+v, want one row", stats.Fallbacks)
	}
	row := stats.Fallbacks[0]
	if row.Model != "ecnu-lite" || row.Steps != 1 || row.Usage != fallback {
		t.Fatalf("fallback row = %+v, want the one failed-over step", row)
	}
	if !validTurnStats(stats) {
		t.Fatal("a turn with a fallback row is a valid measurement")
	}
	if split := stats.Usage.InputTokens - row.Usage.InputTokens; split != 200 {
		t.Fatalf("requested-model share = %d, want 200 after removing the fallback", split)
	}
}

// The usual turn records nothing new, which is what keeps its ledger readable by a
// build that predates the fallback rows.
func TestFallbackStepKeepsPriorSnapshot(t *testing.T) {
	usage := probe.Usage{OutputTokens: 1}
	before := (TurnStats{}).StepServed("primary", "backup", usage, probe.CallTiming{})
	after := before.StepServed("primary", "backup", usage, probe.CallTiming{})
	if before.Fallbacks[0].Steps != 1 || after.Fallbacks[0].Steps != 2 {
		t.Fatalf("previous steps=%d current steps=%d", before.Fallbacks[0].Steps, after.Fallbacks[0].Steps)
	}
}

func TestTurnStatsRecordNothingWhenEveryStepRanWhereAsked(t *testing.T) {
	stats := TurnStats{}
	stats = stats.StepServed("ecnu-max", "ecnu-max", probe.Usage{OutputTokens: 5}, probe.CallTiming{DoneMS: 100})
	if stats.Fallbacks != nil {
		t.Fatalf("fallbacks = %+v, want none on a turn that never failed over", stats.Fallbacks)
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "fallbacks") {
		t.Fatalf("ledger row = %s, want no fallback field", raw)
	}
}

// A fallback row that cannot describe a real call means the record is damaged.
func TestValidTurnStatsRejectsBrokenFallback(t *testing.T) {
	base := TurnStats{Usage: probe.Usage{OutputTokens: 5}, Steps: 1}
	broken := base
	broken.Fallbacks = []ModelUsage{{Steps: 1, Usage: probe.Usage{OutputTokens: 1}}}
	if validTurnStats(broken) {
		t.Fatal("a fallback row without a model must be refused")
	}
	broken.Fallbacks = []ModelUsage{{Model: "ecnu-lite", Usage: probe.Usage{OutputTokens: 1}}}
	if validTurnStats(broken) {
		t.Fatal("a fallback row without steps must be refused")
	}
	broken.Fallbacks = []ModelUsage{{Model: "ecnu-lite", Steps: 1}}
	if validTurnStats(broken) {
		t.Fatal("a fallback row without usage must be refused")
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
