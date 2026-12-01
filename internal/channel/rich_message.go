package channel

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// SegmentType names a piece of a message independently of the provider. The
// stored Envelope keeps its own flat Message on purpose: rewriting that struct
// would change the on-disk channel state that earlier releases already wrote.
// A RichMessage is therefore the adapter-facing view only.
type SegmentType string

const (
	SegText    SegmentType = "text"
	SegImage   SegmentType = "image"
	SegSticker SegmentType = "sticker"
	SegAudio   SegmentType = "audio"
	SegReply   SegmentType = "reply"
	SegAt      SegmentType = "at"
	SegPoke    SegmentType = "poke"
	// SegSplit is never carried by a provider. It marks where the character chose
	// to break the reply into separate bubbles.
	SegSplit SegmentType = "split"
)

// Segment is one piece of a rich message. Caption carries text a model can read
// when the original is not text itself: a sticker's tag, an image's description,
// or a voice message's transcript.
type Segment struct {
	Type     SegmentType `json:"type"`
	Text     string      `json:"text,omitempty"`
	MediaURL string      `json:"media_url,omitempty"`
	LocalRef string      `json:"local_ref,omitempty"`
	ReplyID  string      `json:"reply_id,omitempty"`
	TargetID string      `json:"target_id,omitempty"`
	Caption  string      `json:"caption,omitempty"`
}

// RichMessage is the protocol-independent view an adapter produces and a
// channel consumes. Scope distinguishes a private chat from a group, because
// bionic behaviour (lurking, reactive emoji) only applies to the latter.
type RichMessage struct {
	Channel    string    `json:"channel"`
	Scope      string    `json:"scope"`
	ChatID     string    `json:"chat_id"`
	SenderID   string    `json:"sender_id"`
	SenderName string    `json:"sender_name"`
	MessageID  string    `json:"message_id"`
	Mentioned  bool      `json:"mentioned"`
	Segments   []Segment `json:"segments"`
	Timestamp  int64     `json:"timestamp"`
}

// Text returns the readable text of a message: literal text plus the captions of
// anything else, in order. This is what a model reads when a chat is not a web UI.
func (m RichMessage) Text() string {
	parts := make([]string, 0, len(m.Segments))
	for _, segment := range m.Segments {
		switch segment.Type {
		case SegText:
			if text := strings.TrimSpace(segment.Text); text != "" {
				parts = append(parts, text)
			}
		default:
			if caption := strings.TrimSpace(segment.Caption); caption != "" {
				parts = append(parts, caption)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// HasMedia reports whether the message carries anything other than text, which
// decides whether it needs multimodal handling before reaching a model.
func (m RichMessage) HasMedia() bool {
	for _, segment := range m.Segments {
		if segment.Type == SegImage || segment.Type == SegAudio || segment.Type == SegSticker {
			return true
		}
	}
	return false
}

var (
	errEmptySegment      = errors.New("onebot message segment is empty")
	errCQCodeUnsupported = errors.New("onebot CQ-coded string is not supported")
	errSegmentTooLarge   = errors.New("onebot message segment is too large")
)

// oneBotSegment is the wire form of a OneBot v11 message segment. Only the fields
// this adapter reads are declared; anything else is ignored rather than rejected,
// because providers add fields freely.
type oneBotSegment struct {
	Type string `json:"type"`
	Data struct {
		Text    string `json:"text"`
		File    string `json:"file"`
		URL     string `json:"url"`
		Summary string `json:"summary"`
		QQ      string `json:"qq"`
		ID      string `json:"id"`
	} `json:"data"`
}

// ParseOneBotSegments turns a OneBot v11 `message` field into segments. The field
// is either a plain string (CQ-coded or literal text) or an array of segments.
// Unknown segment types are kept as text captions so nothing a person sent is
// silently dropped; a message that arrives empty is an error.
func ParseOneBotSegments(raw json.RawMessage) ([]Segment, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, errEmptySegment
	}
	if trimmed[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return nil, errEmptySegment
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return nil, errEmptySegment
		}
		if strings.Contains(text, "[CQ:") {
			// A CQ-coded message means the provider sent the legacy string form.
			// Passing it on would show the model transport syntax as if a person
			// had typed it.
			return nil, errCQCodeUnsupported
		}
		if len(text) > 64<<10 {
			return nil, errSegmentTooLarge
		}
		return []Segment{{Type: SegText, Text: text}}, nil
	}
	var wire []oneBotSegment
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, errEmptySegment
	}
	segments := make([]Segment, 0, len(wire))
	for _, item := range wire {
		switch item.Type {
		case "text":
			if strings.TrimSpace(item.Data.Text) == "" {
				continue
			}
			segments = append(segments, Segment{Type: SegText, Text: item.Data.Text})
		case "image":
			segments = append(segments, Segment{Type: SegImage, MediaURL: item.Data.URL, LocalRef: item.Data.File, Caption: captionOr(item.Data.Summary, "[图片]")})
		case "mface", "face":
			segments = append(segments, Segment{Type: SegSticker, MediaURL: item.Data.URL, LocalRef: item.Data.File, Caption: captionOr(item.Data.Summary, "[表情]")})
		case "record", "audio":
			segments = append(segments, Segment{Type: SegAudio, MediaURL: item.Data.URL, LocalRef: item.Data.File, Caption: captionOr(item.Data.Summary, "[语音]")})
		case "at":
			segments = append(segments, Segment{Type: SegAt, TargetID: item.Data.QQ})
		case "reply":
			segments = append(segments, Segment{Type: SegReply, ReplyID: item.Data.ID})
		case "poke":
			segments = append(segments, Segment{Type: SegPoke, TargetID: item.Data.QQ})
		default:
			// A segment the model can be told about beats a dropped message.
			if summary := strings.TrimSpace(item.Data.Summary); summary != "" {
				segments = append(segments, Segment{Type: SegText, Text: summary})
			}
		}
	}
	if len(segments) == 0 {
		return nil, errEmptySegment
	}
	return segments, nil
}

// AddressedTo reports whether this message names the bot, either by an at-segment
// carrying its account or by a reply quoting one of its messages. Group attention
// decisions turn on being addressed, so it is derived here instead of by callers.
func (m RichMessage) AddressedTo(selfID string) bool {
	if m.Mentioned {
		return true
	}
	if selfID == "" {
		return false
	}
	for _, segment := range m.Segments {
		if segment.Type == SegAt && segment.TargetID == selfID {
			return true
		}
	}
	return false
}

func captionOr(value, fallback string) string {
	if text := strings.TrimSpace(value); text != "" {
		return text
	}
	return fallback
}

// Action tags let a reply carry something other than text: a sticker to send, a
// poke, a voice line, or the point where the character would naturally split the
// reply into separate bubbles.
const (
	actionSticker = "sticker"
	actionPoke    = "poke"
	actionVoice   = "voice"
	actionReply   = "reply"
	actionSplit   = "split"
)

// ParseReplySegments reads `[sticker:开心]`, `[poke]`, `[voice:嗯嗯]`, `[reply:id]`
// and `[split]` out of a reply and returns the reply as ordered segments: the text
// between the tags, and an action segment for each tag. Order matters because a
// sticker belongs where the character used it, not at the end of the reply.
// An unrecognized tag stays in the text: guessing at intent is worse than showing
// what the model wrote.
func ParseReplySegments(input string) []Segment {
	if input == "" {
		return nil
	}
	var segments []Segment
	rest := input
	for {
		open := strings.Index(rest, "[")
		if open < 0 {
			segments = appendTextSegment(segments, rest)
			break
		}
		closeAt := strings.Index(rest[open:], "]")
		if closeAt < 0 {
			segments = appendTextSegment(segments, rest)
			break
		}
		segments = appendTextSegment(segments, rest[:open])
		tag := rest[open+1 : open+closeAt]
		if segment, ok := parseActionTag(tag); ok {
			segments = append(segments, segment)
		} else {
			segments = appendTextSegment(segments, rest[open:open+closeAt+1])
		}
		rest = rest[open+closeAt+1:]
	}
	return segments
}

// appendTextSegment appends text, merging into a preceding text segment. Without
// the merge an unknown tag would split one sentence into three, and the bubble
// planner would then send it as three separate messages.
func appendTextSegment(segments []Segment, text string) []Segment {
	if text == "" {
		return segments
	}
	if n := len(segments); n > 0 && segments[n-1].Type == SegText {
		segments[n-1].Text += text
		return segments
	}
	return append(segments, Segment{Type: SegText, Text: text})
}

func parseActionTag(tag string) (Segment, bool) {
	name, value, hasValue := strings.Cut(strings.TrimSpace(tag), ":")
	value = strings.TrimSpace(value)
	switch strings.ToLower(strings.TrimSpace(name)) {
	case actionSplit:
		return Segment{Type: SegSplit}, true
	case actionPoke:
		return Segment{Type: SegPoke, Caption: value}, true
	case actionSticker:
		if value == "" {
			return Segment{}, false
		}
		return Segment{Type: SegSticker, Caption: value}, true
	case actionVoice:
		if value == "" {
			return Segment{}, false
		}
		return Segment{Type: SegAudio, Caption: value}, true
	case actionReply:
		if !hasValue || value == "" {
			return Segment{}, false
		}
		return Segment{Type: SegReply, ReplyID: value}, true
	}
	return Segment{}, false
}

// Markdown that reads as formatting on the web but as noise in a chat window.
var markdownBold = strings.NewReplacer("**", "", "__", "")

// PlainIMText removes the Markdown that would look like debris in an IM bubble.
// Code blocks and inline code are kept verbatim: a person asking for a command
// needs the command, not a summary of it.
func PlainIMText(input string) string {
	if input == "" {
		return ""
	}
	lines := strings.Split(input, "\n")
	out := make([]string, 0, len(lines))
	inCode := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			out = append(out, line)
			continue
		}
		if inCode {
			out = append(out, line)
			continue
		}
		if heading := trimHeading(trimmed); heading != "" {
			out = append(out, heading)
			continue
		}
		if bullet := trimBullet(line); bullet != "" {
			out = append(out, bullet)
			continue
		}
		out = append(out, markdownBold.Replace(line))
	}
	text := strings.TrimSpace(strings.Join(out, "\n"))
	if utf8.RuneCountInString(text) > 60<<10 {
		text = truncateRunes(text, 60<<10)
	}
	return text
}

func trimHeading(trimmed string) string {
	if !strings.HasPrefix(trimmed, "#") {
		return ""
	}
	rest := strings.TrimLeft(trimmed, "#")
	if rest == "" || rest[0] != ' ' {
		return ""
	}
	return strings.TrimSpace(rest)
}

func trimBullet(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	if len(trimmed) < 3 {
		return ""
	}
	switch trimmed[:2] {
	case "- ", "* ", "+ ":
		return strings.TrimSpace(trimmed[2:])
	}
	return ""
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}
