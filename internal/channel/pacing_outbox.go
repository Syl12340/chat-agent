package channel

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Bionic pacing: an IM reply is not one 400-character Markdown block delivered in
// 200ms. It is a few short bubbles, typed at a speed a person could plausibly type.
// The numbers below are the design values from the bionic scheme, named so a
// deployment can see what it is tuning instead of finding magic constants.

const (
	// An answer longer than this is worth breaking into separate bubbles. Below
	// it, splitting reads as stutter rather than as someone thinking.
	bubbleMaxRunes = 65
	// A fragment shorter than this is glued to its neighbour; "嗯。" on its own is
	// not a bubble anybody sends on purpose.
	bubbleMinRunes = 6
	// Upper bound on bubbles per reply. Shared with the web projection and the
	// AstrBot gateway so all surfaces show the same shape of answer.
	bubbleLimit = MaxReplyBubbles

	firstBaseDelay    = 500 * time.Millisecond
	firstPerRuneDelay = 35 * time.Millisecond
	firstMinDelay     = 600 * time.Millisecond
	firstMaxDelay     = 2600 * time.Millisecond

	nextBaseDelay    = 700 * time.Millisecond
	nextPerRuneDelay = 45 * time.Millisecond
	nextMinDelay     = 900 * time.Millisecond
	nextMaxDelay     = 3800 * time.Millisecond
	jitterFraction   = 0.2
)

// Bubble is one message sent to a chat: its text plus any action carried with it.
type Bubble struct {
	Segments []Segment
}

// Text joins the text segments of a bubble. Actions contribute nothing.
func (b Bubble) Text() string {
	parts := make([]string, 0, len(b.Segments))
	for _, segment := range b.Segments {
		if segment.Type == SegText {
			parts = append(parts, segment.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

// Actions returns the non-text segments in order: stickers, pokes, voice lines.
func (b Bubble) Actions() []Segment {
	actions := make([]Segment, 0, len(b.Segments))
	for _, segment := range b.Segments {
		if segment.Type != SegText {
			actions = append(actions, segment)
		}
	}
	return actions
}

// Pace is a whole reply as bubbles plus the wait before each one.
type Pace struct {
	Bubbles []Bubble
	Delays  []time.Duration
}

// Empty reports whether there is nothing to send.
func (p Pace) Empty() bool { return len(p.Bubbles) == 0 }

// PaceOptions controls planning.
type PaceOptions struct {
	// Single keeps the reply in one bubble, for a role whose rhythm is one answer.
	Single bool
	// Jitter returns a value in [-1, 1); nil means no variation, which is what a
	// test wants and what a person would notice as robotic in production.
	Jitter func() float64
}

// PlanPace turns a finished reply into bubbles and per-bubble delays. Explicit
// split tags decide the breaks; otherwise a long answer is broken at sentence
// ends, and anything short stays one bubble.
func PlanPace(reply string, opts PaceOptions) Pace {
	bubbles := planBubbles(ParseReplySegments(reply), opts.Single)
	if len(bubbles) == 0 {
		return Pace{}
	}
	delays := make([]time.Duration, len(bubbles))
	for i := range bubbles {
		delays[i] = typingDelay(utf8.RuneCountInString(bubbles[i].Text()), i == 0, opts.Jitter)
	}
	return Pace{Bubbles: bubbles, Delays: delays}
}

func planBubbles(segments []Segment, single bool) []Bubble {
	if len(segments) == 0 {
		return nil
	}
	if single {
		joined := PlainIMText(collectText(segments))
		var bubbles []Bubble
		if joined != "" {
			bubbles = append(bubbles, Bubble{Segments: []Segment{{Type: SegText, Text: joined}}})
		}
		return append(bubbles, actionOnlyBubbles(segments)...)
	}
	var blocks [][]Segment
	var pending []Segment
	flush := func() {
		if len(pending) > 0 {
			blocks = append(blocks, pending)
			pending = nil
		}
	}
	for _, segment := range segments {
		switch segment.Type {
		case SegSplit:
			flush()
		case SegText:
			for _, piece := range splitLongText(PlainIMText(segment.Text)) {
				pending = append(pending, Segment{Type: SegText, Text: piece})
				flush()
			}
		default:
			flush()
			blocks = append(blocks, []Segment{segment})
		}
	}
	flush()
	bubbles := make([]Bubble, 0, len(blocks))
	for _, block := range blocks {
		// A block that is nothing but whitespace would become an empty bubble.
		if len(block) == 1 && block[0].Type == SegText && strings.TrimSpace(block[0].Text) == "" {
			continue
		}
		bubbles = append(bubbles, Bubble{Segments: block})
	}
	return squeezeBubbles(bubbles)
}

func collectText(segments []Segment) string {
	var out strings.Builder
	for _, segment := range segments {
		if segment.Type == SegText {
			out.WriteString(segment.Text)
		}
	}
	return out.String()
}

func actionOnlyBubbles(segments []Segment) []Bubble {
	var bubbles []Bubble
	for _, segment := range segments {
		if segment.Type != SegText {
			bubbles = append(bubbles, Bubble{Segments: []Segment{segment}})
		}
	}
	return bubbles
}

// splitLongText breaks an over-long answer at sentence ends, gluing fragments that
// are too short to stand as a bubble of their own.
func splitLongText(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if utf8.RuneCountInString(text) <= bubbleMaxRunes {
		return []string{text}
	}
	var sentences []string
	var current strings.Builder
	for _, r := range text {
		current.WriteRune(r)
		if isSentenceEnd(r) {
			sentences = append(sentences, strings.TrimSpace(current.String()))
			current.Reset()
		}
	}
	if tail := strings.TrimSpace(current.String()); tail != "" {
		sentences = append(sentences, tail)
	}
	merged := make([]string, 0, len(sentences))
	for _, sentence := range sentences {
		if sentence == "" {
			continue
		}
		if len(merged) > 0 && utf8.RuneCountInString(sentence) < bubbleMinRunes {
			merged[len(merged)-1] += sentence
			continue
		}
		merged = append(merged, sentence)
	}
	if len(merged) == 0 {
		return []string{text}
	}
	return merged
}

func isSentenceEnd(r rune) bool {
	switch r {
	case '\u3002', '\uff01', '\uff1f', '\uff5e', '!', '?', '\u2026', '\n':
		return true
	}
	return false
}

// squeezeBubbles keeps a reply inside the bubble limit by folding the overflow into
// one final bubble, so nothing a person was meant to read is dropped.
func squeezeBubbles(bubbles []Bubble) []Bubble {
	if len(bubbles) <= bubbleLimit {
		return bubbles
	}
	kept := bubbles[:bubbleLimit-1]
	last := Bubble{}
	for _, bubble := range bubbles[bubbleLimit-1:] {
		last.Segments = append(last.Segments, bubble.Segments...)
	}
	out := make([]Bubble, 0, bubbleLimit)
	out = append(out, kept...)
	return append(out, last)
}

// typingDelay models how long the character would take to type this bubble.
func typingDelay(runes int, first bool, jitter func() float64) time.Duration {
	base, per, low, high := nextBaseDelay, nextPerRuneDelay, nextMinDelay, nextMaxDelay
	if first {
		base, per, low, high = firstBaseDelay, firstPerRuneDelay, firstMinDelay, firstMaxDelay
	}
	delay := base + time.Duration(runes)*per
	if delay < low {
		delay = low
	}
	if delay > high {
		delay = high
	}
	if jitter != nil {
		offset := float64(delay) * jitterFraction * clampUnit(jitter())
		delay = time.Duration(float64(delay) + offset)
	}
	if floor := firstMinDelay / 2; delay < floor {
		delay = floor
	}
	return delay
}

func clampUnit(value float64) float64 {
	if value < -1 {
		return -1
	}
	if value > 1 {
		return 1
	}
	return value
}

// TrimBubbleText collapses the blank lines a paragraph break leaves behind, which
// would otherwise render as stray gaps inside one chat bubble.
func TrimBubbleText(text string) string {
	return strings.TrimSpace(strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " "))
}
