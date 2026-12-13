package api

import "time"

type groupLine struct {
	at          time.Time
	event, text string
}

// Per-integration, limited to authenticated allowlisted group events. Only
// the decision model sees the background. It never becomes an app memory.
func (o *oneBotIntegration) recentGroup(chat, event, text string, now time.Time) []string {
	o.repliedMu.Lock()
	defer o.repliedMu.Unlock()
	if o.background == nil {
		o.background = make(map[string][]groupLine)
	}
	const ttl = 10 * time.Minute
	for id, items := range o.background {
		if now.Sub(items[len(items)-1].at) > ttl {
			delete(o.background, id)
		}
	}
	lines := o.background[chat]
	var context []string
	seen := false
	for len(lines) > 0 && now.Sub(lines[0].at) > ttl {
		lines = lines[1:]
	}
	for _, line := range lines {
		if line.event == event {
			seen = true
			continue
		}
		context = append(context, line.text)
	}
	if !seen && text != "" {
		if len(lines) == 0 && len(o.background) >= 64 {
			for oldest := range o.background {
				delete(o.background, oldest)
				break
			}
		}
		runes := []rune(text)
		if len(runes) > 160 {
			text = string(runes[:160])
		}
		if len(lines) >= 12 {
			lines = lines[len(lines)-11:]
		}
		o.background[chat] = append(lines, groupLine{now, event, text})
	}
	return context
}
