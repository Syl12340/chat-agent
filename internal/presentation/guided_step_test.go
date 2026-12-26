package presentation

import (
	"strings"
	"testing"
)

func TestGuidedStepRequiresTwoToEightTextualSteps(t *testing.T) {
	base := func(children ...Node) *View {
		return &View{Protocol: Protocol, Version: CompositionVersion, Surface: Panel, Fallback: "摘要",
			Root: Node{Type: "guided_step", Label: "三步理解", Children: children}}
	}
	valid := base(
		Node{Type: "text", Text: "第一步"},
		Node{Type: "callout", Text: "第二步", Tone: "info"},
	)
	if problems := Problems(valid); len(problems) != 0 {
		t.Fatalf("valid guided_step reported problems: %v", problems)
	}
	if problems := Problems(base(Node{Type: "text", Text: "只有一步"})); len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), "guided_step") {
		t.Fatalf("one-step guided_step accepted: %v", problems)
	}
	if problems := Problems(base(Node{Type: "text", Text: "一"}, Node{Type: "text"})); len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), "text 或 label") {
		t.Fatalf("empty step accepted: %v", problems)
	}
	v1 := base(Node{Type: "text", Text: "一"}, Node{Type: "text", Text: "二"})
	v1.Version = Version
	if problems := Problems(v1); len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), "v1") {
		t.Fatalf("guided_step allowed in a v1 card: %v", problems)
	}
}
