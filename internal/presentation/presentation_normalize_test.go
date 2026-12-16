package presentation

import (
	"encoding/json"
	"testing"
)

// The review's card: min 0, max 10, step 6 reaches only 0 and 6, but the default
// said 10. The stored default is snapped to the grid the range input can reach.
func TestNormalizeSnapsCalculatorDefaultToReachableGrid(t *testing.T) {
	raw := `{"version":2,"protocol":"ca.presentation","surface":"panel","fallback":"试算","title":"印刷成本","root":{"type":"calc_interactive","formula":"linear_budget","sliders":[{"label":"份数","min":0,"max":10,"default":10,"step":6},{"label":"单价","min":1,"max":10,"default":2,"step":1}],"unit":"元"}}`
	var view View
	if err := json.Unmarshal([]byte(raw), &view); err != nil {
		t.Fatal(err)
	}
	if err := Validate(&view); err != nil {
		t.Fatalf("the review card was valid before normalization: %v", err)
	}
	Normalize(&view)
	if got := view.Root.Sliders[0].Default; got != 6 {
		t.Fatalf("off-grid default = %v, want the last reachable step 6", got)
	}
	if got := view.Root.Sliders[1].Default; got != 2 {
		t.Fatalf("an on-grid default changed to %v", got)
	}
	if err := Validate(&view); err != nil {
		t.Fatalf("normalized card is invalid: %v", err)
	}
}

func TestNormalizeKeepsFractionalGridDefaults(t *testing.T) {
	view := View{Protocol: Protocol, Version: CompositionVersion, Surface: Panel, Fallback: "试算",
		Root: Node{Type: "calc_interactive", Formula: "linear_budget", Sliders: []Slider{
			{Label: "比例", Min: 0.05, Max: 0.35, Step: 0.1, Default: 0.35},
			{Label: "倍数", Min: 1, Max: 5, Step: 1, Default: 2},
		}}}
	Normalize(&view)
	if got := view.Root.Sliders[0].Default; got != 0.35 {
		t.Fatalf("fractional default = %v, want 0.35", got)
	}
	if got := view.Root.Sliders[1].Default; got != 2 {
		t.Fatalf("on-grid default = %v, want 2", got)
	}
}
