package presentation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResolveBindingsReplacesHostFacts(t *testing.T) {
	view := &View{
		Title:    "{{host.summary}}",
		Fallback: "摘要",
		Root: Node{Type: "stack", Children: []Node{
			{Type: "text", Text: "状态：{{job.abc.status}}，未知：{{ nope }}"},
			{Type: "table", Headers: []string{"{{host.summary}}"}, Rows: [][]string{{"{{job.abc.status}}"}}},
		}},
	}
	ResolveBindings(view, func(path string) (string, bool) {
		switch path {
		case "host.summary":
			return "3 个会话", true
		case "job.abc.status":
			return "running", true
		}
		return "", false
	})
	if view.Title != "3 个会话" {
		t.Fatalf("title = %q", view.Title)
	}
	if got := view.Root.Children[0].Text; got != "状态：running，未知：—" {
		t.Fatalf("text = %q", got)
	}
	if view.Root.Children[1].Headers[0] != "3 个会话" || view.Root.Children[1].Rows[0][0] != "running" {
		t.Fatalf("table binding not resolved: %+v", view.Root.Children[1])
	}
	// Resolution is a display-time transformation: a fresh view with the same
	// placeholder reflects the new host value rather than a frozen snapshot.
	fresh := &View{Fallback: "摘要", Root: Node{Type: "stack", Children: []Node{{Type: "text", Text: "{{host.summary}}"}}}}
	ResolveBindings(fresh, func(path string) (string, bool) { return "changed", path == "host.summary" })
	if fresh.Root.Children[0].Text != "changed" {
		t.Fatalf("fresh resolution = %q", fresh.Root.Children[0].Text)
	}
}

func TestSurfaceActionValidate(t *testing.T) {
	good := SurfaceAction{SurfaceID: "s", Revision: 1, Action: "apply_params", Payload: json.RawMessage(`{"values":[1,2],"formula":"linear_budget"}`)}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	if text := good.TurnText(); !strings.Contains(text, "linear_budget") || !strings.Contains(text, "apply_params") {
		t.Fatalf("turn text = %q", text)
	}
	bad := []SurfaceAction{
		{SurfaceID: "s", Revision: 1, Action: "exec"},
		{SurfaceID: "s", Revision: 0, Action: "next_step"},
		{SurfaceID: "s", Revision: 1, Action: "submit_form", Payload: json.RawMessage(`[1]`)},
		{SurfaceID: "s", Revision: 1, Action: "submit_form", Payload: json.RawMessage(`{"a":` + strings.Repeat("[", 70) + strings.Repeat("]", 70) + `}`)},
		{SurfaceID: "s", Revision: 1, Action: "submit_form", Payload: json.RawMessage(`{"text":"` + strings.Repeat("长", 501) + `"}`)},
	}
	for i, action := range bad {
		if err := action.Validate(); err == nil {
			t.Errorf("case %d accepted: %+v", i, action)
		}
	}
}

func TestProblemsNameTheField(t *testing.T) {
	view := &View{Protocol: Protocol, Version: CompositionVersion, Surface: Panel, Fallback: "摘要",
		Root: Node{Type: "stack", Children: []Node{{Type: "calc_interactive", Formula: "linear_budget",
			Sliders: []Slider{{Label: "数量", Min: 0, Max: 10, Step: 1, Default: 5}}}}}}
	problems := Problems(view)
	if len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), "sliders") {
		t.Fatalf("calculator problems = %v", problems)
	}
	unknown := &View{Protocol: Protocol, Version: CompositionVersion, Surface: Panel, Fallback: "摘要",
		Root: Node{Type: "stack", Children: []Node{{Type: "hologram"}}}}
	if got := Problems(unknown); len(got) == 0 || !strings.Contains(got[0], "children[0].type") {
		t.Fatalf("unknown component problems = %v", got)
	}
}
