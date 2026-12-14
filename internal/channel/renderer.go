package channel

import (
	"strings"
	"unicode/utf8"
)

const componentFallback = "[此回复包含网页交互组件，请在 chat-agent 网页中查看。]"

// RenderText is a deterministic degradation from the Web/PWA response to a
// plain messaging channel. It never exposes chat-ui declarations themselves.
func RenderText(input string) string {
	lines := strings.Split(input, "\n")
	out := make([]string, 0, len(lines))
	inComponent := false
	hadComponent := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inComponent && strings.HasPrefix(trimmed, "```chat-ui") {
			inComponent = true
			hadComponent = true
			continue
		}
		if inComponent {
			if strings.HasPrefix(trimmed, "```") {
				inComponent = false
			}
			continue
		}
		out = append(out, line)
	}
	text := strings.TrimSpace(strings.Join(out, "\n"))
	if hadComponent {
		if text != "" {
			text += "\n\n"
		}
		text += componentFallback
	}
	if len(text) > 60<<10 {
		cut := 60 << 10
		for cut > 0 && !utf8.ValidString(text[:cut]) {
			cut--
		}
		text = text[:cut] + "\n\n[回复过长，完整内容请在 chat-agent 网页中查看。]"
	}
	return text
}

// VisibleText is what the reply reads as when it stays one message: the explicit
// separator becomes the blank line it stands for. The separator only applies
// outside code fences, where the same three characters are the reply's own
// content and rewriting them would corrupt whatever the person was shown.
func VisibleText(input string) string {
	text := RenderText(input)
	parts, explicit := explicitBubbles(text)
	if !explicit {
		return text
	}
	return strings.Join(parts, "\n\n")
}

// explicitBubbles splits on the legacy explicit separator, but only where it is a
// separator. Inside a fence it is content, and a fence is tracked across lines so a
// reply that merely mentions the characters is not broken apart.
func explicitBubbles(text string) ([]string, bool) {
	var parts, current []string
	flush := func() {
		if joined := strings.TrimSpace(strings.Join(current, "\n")); joined != "" {
			parts = append(parts, joined)
		}
		current = current[:0]
	}
	explicit, inFence := false, false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			current = append(current, line)
			continue
		}
		if inFence || !strings.Contains(line, "|||") {
			current = append(current, line)
			continue
		}
		explicit = true
		for i, piece := range strings.Split(line, "|||") {
			if i > 0 {
				flush()
			}
			if piece = strings.TrimSpace(piece); piece != "" {
				current = append(current, piece)
			}
		}
	}
	flush()
	return parts, explicit
}

// MaxReplyBubbles is the most IM messages one reply is projected onto. The web
// projection, the pacing planner and the AstrBot gateway all validate against this
// one limit instead of each keeping their own copy.
const MaxReplyBubbles = 3

// RenderBubbles projects a short conversational reply into at most three IM
// messages. It mirrors the web projection: explicit legacy separators and
// short blank-line paragraphs may split, while Markdown structures remain one
// atomic message. Sending remains one delivery intent, so a partial platform
// send is settled as unknown rather than retried piecemeal.
func RenderBubbles(input string) []string {
	text := RenderText(input)
	if text == "" {
		return nil
	}
	parts, explicit := explicitBubbles(text)
	visible := text
	if explicit {
		visible = strings.Join(parts, "\n\n")
	} else {
		// No marker: short blank-line paragraphs may still split, which is the
		// shape a conversational reply usually has.
		parts = blankLineBubbles(text)
	}
	if utf8.RuneCountInString(text) > 1200 || structuredReply(visible) {
		return []string{strings.TrimSpace(visible)}
	}
	if len(parts) < 2 || len(parts) > MaxReplyBubbles {
		return []string{strings.TrimSpace(visible)}
	}
	for _, part := range parts {
		if utf8.RuneCountInString(part) > 600 {
			return []string{strings.TrimSpace(visible)}
		}
	}
	return parts
}

func blankLineBubbles(text string) []string {
	var parts []string
	for _, item := range strings.Split(text, "\n\n") {
		if item = strings.TrimSpace(item); item != "" {
			parts = append(parts, item)
		}
	}
	return parts
}

func structuredReply(text string) bool {
	if strings.ContainsAny(text, "`$\\[]<>|~") {
		return true
	}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "    ") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			return true
		}
		if len(trimmed) >= 2 && trimmed[0] >= '0' && trimmed[0] <= '9' && (trimmed[1] == '.' || trimmed[1] == ')') {
			return true
		}
	}
	return false
}
