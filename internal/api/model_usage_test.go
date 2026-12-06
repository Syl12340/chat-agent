package api

import (
	"testing"

	"chat-agent/internal/probe"
	"chat-agent/internal/turns"
)

// Usage is reported per model, so a turn that failed a step over to the fallback
// model must not hand its whole cost to the model the person picked.
func TestModelUsageSplitsFailedOverSteps(t *testing.T) {
	primary := probe.Usage{InputTokens: 200, OutputTokens: 40}
	fallback := probe.Usage{InputTokens: 50, OutputTokens: 5}
	stats := turns.TurnStats{}
	stats = stats.StepServed("ecnu-max", "ecnu-max", primary, probe.CallTiming{FirstTokenMS: 400, DoneMS: 1000})
	stats = stats.StepServed("ecnu-max", "ecnu-lite", fallback, probe.CallTiming{FirstTokenMS: 100, DoneMS: 500})
	byModel := map[string]*modelMeasurements{}
	splitModelUsage(byModel, turns.Turn{Model: "ecnu-max", Stats: stats})

	if len(byModel) != 2 {
		t.Fatalf("models = %d, want one row per route that served a step", len(byModel))
	}
	if row := byModel["ecnu-max"]; row == nil || row.Calls != 1 || row.Usage != primary {
		t.Fatalf("requested row = %+v, want only the step it served", row)
	}
	if row := byModel["ecnu-lite"]; row == nil || row.Calls != 1 || row.Usage != fallback {
		t.Fatalf("fallback row = %+v, want the failed-over step", row)
	}
	// The rows are a split of one total, never an addition to it.
	total := probe.Usage{}
	total.Add(byModel["ecnu-max"].Usage)
	total.Add(byModel["ecnu-lite"].Usage)
	if total != stats.Usage {
		t.Fatalf("split total = %+v, want the turn total %+v", total, stats.Usage)
	}
}

// A turn whose very first step failed over was served entirely by the fallback, so
// the requested model has nothing left to claim.
func TestModelUsageOmitsRequestedModelWhenEveryStepFailedOver(t *testing.T) {
	fallback := probe.Usage{InputTokens: 50, OutputTokens: 5}
	stats := turns.TurnStats{}
	stats = stats.StepServed("ecnu-max", "ecnu-lite", fallback, probe.CallTiming{DoneMS: 500})
	byModel := map[string]*modelMeasurements{}
	splitModelUsage(byModel, turns.Turn{Model: "ecnu-max", Stats: stats})
	if len(byModel) != 1 {
		t.Fatalf("models = %+v, want only the fallback", byModel)
	}
	if row := byModel["ecnu-lite"]; row == nil || row.Calls != 1 || row.Usage != fallback {
		t.Fatalf("fallback row = %+v, want the whole turn", row)
	}
}

// A record written before statistics could name a route still has to be attributed.
func TestModelUsageUsesRequestedModelWithoutFallbacks(t *testing.T) {
	byModel := map[string]*modelMeasurements{}
	usage := probe.Usage{InputTokens: 5, OutputTokens: 1}
	splitModelUsage(byModel, turns.Turn{Model: "legacy-model", Stats: turns.TurnStats{Steps: 1, Usage: usage}})
	if row := byModel["legacy-model"]; row == nil || row.Calls != 1 || row.Usage != usage {
		t.Fatalf("row = %+v, want the requested model", row)
	}
}
