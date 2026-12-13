package channel

import (
	"strings"
	"testing"
)

func TestRenderTextHidesChatUIDeclaration(t *testing.T) {
	input := "先看这个：\n\n```chat-ui\n{\"schema_version\":1,\"id\":\"x\"}\n```\n\n最后一句。"
	got := RenderText(input)
	if strings.Contains(got, "schema_version") || !strings.Contains(got, "先看这个") || !strings.Contains(got, "最后一句") || !strings.Contains(got, "网页交互组件") {
		t.Fatalf("rendered text = %q", got)
	}
}

func TestRenderBubbles(t *testing.T) {
	got := RenderBubbles("我在。\n\n慢慢说。\n\n不用急。")
	if len(got) != 3 || got[1] != "慢慢说。" {
		t.Fatalf("short conversational reply was not split: %#v", got)
	}
	if got = RenderBubbles("- 第一项\n\n- 第二项"); len(got) != 1 {
		t.Fatalf("structured reply was split: %#v", got)
	}
}

// The separator is a marker. Inside a code fence the same three characters are the
// reply's own content, and rewriting them there corrupts what the person was shown.
func TestRenderBubblesKeepsSeparatorInsideCodeFence(t *testing.T) {
	code := "看这段：\n\n```go\nconst sep = \"|||\" // 保留\n```\n\n就是这样。"
	got := RenderBubbles(code)
	if len(got) != 1 {
		t.Fatalf("a reply with one code fence was split into %d parts: %#v", len(got), got)
	}
	if !strings.Contains(got[0], `"|||"`) {
		t.Fatalf("the separator inside the fence was rewritten: %q", got[0])
	}
	if visible := VisibleText(code); !strings.Contains(visible, `"|||"`) {
		t.Fatalf("VisibleText rewrote content inside the fence: %q", visible)
	}
}

// Outside a fence the same characters are the marker the reply uses to ask for
// separate messages, so they still split.
func TestRenderBubblesSplitsOnSeparatorOutsideFence(t *testing.T) {
	got := RenderBubbles("第一句。|||第二句。")
	if len(got) != 2 || got[0] != "第一句。" || got[1] != "第二句。" {
		t.Fatalf("reply = %#v, want two bubbles", got)
	}
}

// A reply that only mentions the characters, with no fence around them, is content
// too once it is structured Markdown - it just must not be rewritten.
func TestVisibleTextLeavesContentWithoutFences(t *testing.T) {
	got := VisibleText("单个回复，没有分隔符。")
	if got != "单个回复，没有分隔符。" {
		t.Fatalf("VisibleText = %q", got)
	}
}
