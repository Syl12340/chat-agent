package channel

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseOneBotSegmentsReadsRichContent(t *testing.T) {
	raw := json.RawMessage(`[
		{"type":"text","data":{"text":"看这个"}},
		{"type":"image","data":{"url":"https://example.test/a.png","file":"a.png","summary":"[图片]"}},
		{"type":"mface","data":{"summary":"[开心]","url":"https://example.test/s.gif"}},
		{"type":"record","data":{"url":"https://example.test/v.amr"}},
		{"type":"at","data":{"qq":"10001"}},
		{"type":"reply","data":{"id":"42"}}
	]`)
	segments, err := ParseOneBotSegments(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := []SegmentType{SegText, SegImage, SegSticker, SegAudio, SegAt, SegReply}
	if len(segments) != len(want) {
		t.Fatalf("segments = %d, want %d", len(segments), len(want))
	}
	for i, kind := range want {
		if segments[i].Type != kind {
			t.Errorf("segment %d = %q, want %q", i, segments[i].Type, kind)
		}
	}
	if segments[1].MediaURL != "https://example.test/a.png" || segments[1].Caption != "[图片]" {
		t.Errorf("image segment = %+v", segments[1])
	}
	if segments[4].TargetID != "10001" || segments[5].ReplyID != "42" {
		t.Errorf("at/reply segment = %+v / %+v", segments[4], segments[5])
	}
}

func TestParseOneBotSegmentsAcceptsPlainString(t *testing.T) {
	segments, err := ParseOneBotSegments(json.RawMessage(`"你好呀"`))
	if err != nil || len(segments) != 1 || segments[0].Text != "你好呀" {
		t.Fatalf("segments = %+v, err = %v", segments, err)
	}
}

func TestParseOneBotSegmentsRejectsEmpty(t *testing.T) {
	for _, raw := range []string{`""`, `[]`, ` `} {
		if _, err := ParseOneBotSegments(json.RawMessage(raw)); err == nil {
			t.Errorf("%q should not parse", raw)
		}
	}
}

func TestRichMessageTextUsesCaptions(t *testing.T) {
	message := RichMessage{Segments: []Segment{
		{Type: SegText, Text: "你看"},
		{Type: SegSticker, Caption: "[开心]"},
		{Type: SegAudio, Caption: "[语音]"},
		{Type: SegImage, Caption: "[图片]"},
	}}
	if text := message.Text(); text != "你看\n[开心]\n[语音]\n[图片]" {
		t.Errorf("text = %q", text)
	}
	if !message.HasMedia() {
		t.Error("message with image should report media")
	}
}

func TestAddressedToMatchesAccountOrExplicitMention(t *testing.T) {
	message := RichMessage{Segments: []Segment{{Type: SegAt, TargetID: "999"}}}
	if message.AddressedTo("999") != true {
		t.Error("at-segment naming the account should count as addressed")
	}
	if message.AddressedTo("111") != false {
		t.Error("at-segment naming someone else must not count")
	}
	if (RichMessage{Mentioned: true}).AddressedTo("") != true {
		t.Error("explicit Mentioned must count")
	}
}

func TestParseReplySegmentsKeepsOrder(t *testing.T) {
	segments := ParseReplySegments("先说这个[sticker:开心]然后再说[poke]最后一句")
	types := make([]SegmentType, 0, len(segments))
	for _, segment := range segments {
		types = append(types, segment.Type)
	}
	want := []SegmentType{SegText, SegSticker, SegText, SegPoke, SegText}
	if len(types) != len(want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
	for i := range want {
		if types[i] != want[i] {
			t.Fatalf("types = %v, want %v", types, want)
		}
	}
	if segments[1].Caption != "开心" {
		t.Errorf("sticker tag = %q", segments[1].Caption)
	}
}

func TestParseReplySegmentsLeavesUnknownTagsAsText(t *testing.T) {
	segments := ParseReplySegments("结果是 [unknown:thing] 这样")
	if len(segments) != 1 || segments[0].Type != SegText {
		t.Fatalf("segments = %+v", segments)
	}
	if !strings.Contains(segments[0].Text, "[unknown:thing]") {
		t.Errorf("unknown tag should stay in the text, got %q", segments[0].Text)
	}
}

func TestPlainIMTextDropsMarkdownButKeepsCode(t *testing.T) {
	input := "### 标题\n**重点**在这\n- 第一项\n- 第二项\n```\ngo test ./...\n```"
	got := PlainIMText(input)
	for _, unwanted := range []string{"###", "**", "- "} {
		if strings.Contains(got, unwanted) {
			t.Errorf("output still contains %q: %q", unwanted, got)
		}
	}
	if !strings.Contains(got, "go test ./...") {
		t.Errorf("code block was lost: %q", got)
	}
	if !strings.Contains(got, "标题") || !strings.Contains(got, "重点") {
		t.Errorf("content was lost: %q", got)
	}
}

func TestPlanPaceKeepsShortReplyInOneBubble(t *testing.T) {
	pace := PlanPace("在的，怎么了？", PaceOptions{})
	if len(pace.Bubbles) != 1 {
		t.Fatalf("bubbles = %d, want 1", len(pace.Bubbles))
	}
	if pace.Bubbles[0].Text() != "在的，怎么了？" {
		t.Errorf("text = %q", pace.Bubbles[0].Text())
	}
	if len(pace.Delays) != 1 {
		t.Fatalf("delays = %v", pace.Delays)
	}
}

func TestPlanPaceSplitsLongReplyAtSentenceEnds(t *testing.T) {
	reply := "我今天下午去图书馆借了两本书，一本是讲分布式系统的，另一本讲编译原理。回来路上顺便买了杯奶茶，结果发现忘了拿吸管。晚上打算先把分布式那本翻一翻，看能不能把之前那个一致性问题想明白。"
	pace := PlanPace(reply, PaceOptions{})
	if len(pace.Bubbles) < 2 {
		t.Fatalf("long reply produced %d bubble(s): %+v", len(pace.Bubbles), pace.Bubbles)
	}
	if len(pace.Bubbles) > bubbleLimit {
		t.Fatalf("bubbles = %d, exceeds limit %d", len(pace.Bubbles), bubbleLimit)
	}
	joined := ""
	for _, bubble := range pace.Bubbles {
		joined += bubble.Text()
	}
	if strings.Count(joined, "。") != strings.Count(reply, "。") {
		t.Errorf("splitting lost sentence boundaries: %q", joined)
	}
}

func TestPlanPaceHonoursExplicitSplit(t *testing.T) {
	pace := PlanPace("第一句[split]第二句", PaceOptions{})
	if len(pace.Bubbles) != 2 {
		t.Fatalf("bubbles = %d, want 2: %+v", len(pace.Bubbles), pace.Bubbles)
	}
	if pace.Bubbles[0].Text() != "第一句" || pace.Bubbles[1].Text() != "第二句" {
		t.Errorf("bubbles = %q / %q", pace.Bubbles[0].Text(), pace.Bubbles[1].Text())
	}
}

func TestPlanPaceKeepsActionsAsTheirOwnBubbles(t *testing.T) {
	pace := PlanPace("好呀[sticker:开心]", PaceOptions{})
	if len(pace.Bubbles) != 2 {
		t.Fatalf("bubbles = %d, want 2: %+v", len(pace.Bubbles), pace.Bubbles)
	}
	if pace.Bubbles[0].Text() == "" {
		t.Error("first bubble should carry the text")
	}
	actions := pace.Bubbles[1].Actions()
	if len(actions) != 1 || actions[0].Type != SegSticker || actions[0].Caption != "开心" {
		t.Errorf("actions = %+v", actions)
	}
}

func TestPlanPaceSingleKeepsOneBubble(t *testing.T) {
	reply := "第一句。第二句。[sticker:开心]"
	pace := PlanPace(reply, PaceOptions{Single: true})
	textBubbles := 0
	for _, bubble := range pace.Bubbles {
		if bubble.Text() != "" {
			textBubbles++
		}
	}
	if textBubbles != 1 {
		t.Fatalf("single rhythm produced %d text bubbles: %+v", textBubbles, pace.Bubbles)
	}
}

func TestTypingDelayStaysWithinBounds(t *testing.T) {
	first := typingDelay(0, true, nil)
	if first < firstMinDelay {
		t.Errorf("first delay %v below floor %v", first, firstMinDelay)
	}
	long := typingDelay(500, true, nil)
	if long != firstMaxDelay {
		t.Errorf("first delay %v should clamp to %v", long, firstMaxDelay)
	}
	next := typingDelay(0, false, nil)
	if next < nextMinDelay {
		t.Errorf("next delay %v below floor %v", next, nextMinDelay)
	}
	if typingDelay(500, false, nil) != nextMaxDelay {
		t.Errorf("next delay should clamp to %v", nextMaxDelay)
	}
	// Jitter must move the value without escaping the documented band.
	for _, j := range []float64{-1, 1} {
		got := typingDelay(40, true, func() float64 { return j })
		if got <= 0 {
			t.Fatalf("jittered delay = %v", got)
		}
		if got > firstMaxDelay*2 {
			t.Fatalf("jittered delay %v escaped the band", got)
		}
	}
}

func TestSqueezeBubblesFoldsOverflowIntoLast(t *testing.T) {
	bubbles := []Bubble{
		{Segments: []Segment{{Type: SegText, Text: "a"}}},
		{Segments: []Segment{{Type: SegText, Text: "b"}}},
		{Segments: []Segment{{Type: SegText, Text: "c"}}},
		{Segments: []Segment{{Type: SegText, Text: "d"}}},
		{Segments: []Segment{{Type: SegText, Text: "e"}}},
	}
	got := squeezeBubbles(bubbles)
	if len(got) != bubbleLimit {
		t.Fatalf("bubbles = %d, want %d", len(got), bubbleLimit)
	}
	if got[0].Text() != "a" || got[1].Text() != "b" {
		t.Errorf("kept bubbles = %q / %q", got[0].Text(), got[1].Text())
	}
	if got[2].Text() != "cde" {
		t.Errorf("folded bubble = %q, want cde", got[2].Text())
	}
}

func TestPlanPaceEmptyReply(t *testing.T) {
	if pace := PlanPace("", PaceOptions{}); !pace.Empty() {
		t.Errorf("empty reply should produce no bubbles: %+v", pace)
	}
	if pace := PlanPace("   \n  ", PaceOptions{}); !pace.Empty() {
		t.Errorf("whitespace reply should produce no bubbles: %+v", pace)
	}
}

func TestPaceDelaysMatchBubbleCount(t *testing.T) {
	pace := PlanPace("一。二。三。", PaceOptions{})
	if len(pace.Delays) != len(pace.Bubbles) {
		t.Fatalf("delays = %d, bubbles = %d", len(pace.Delays), len(pace.Bubbles))
	}
	for i, delay := range pace.Delays {
		if delay <= 0 {
			t.Errorf("delay %d = %v", i, delay)
		}
		if i > 0 && delay < nextMinDelay/2 {
			t.Errorf("non-first delay %d = %v is below the floor", i, delay)
		}
	}
	_ = time.Duration(0)
}
