package webtools

import "strings"

// WebToolPrefix marks the tools that reach the public internet.
const WebToolPrefix = "web_"

// AvailableForTurn reports whether a step should be offered a tool that goes out to
// the web.
//
// Two facts decide it, and neither is a guess about intent:
//
//   - the person put an address in what they said, so fetching it is the task;
//   - this turn already used a web tool, so the work has started and cutting the
//     rest of the group would strand it half-done.
//
// A conversation with neither gets no web tools at all. Guessing intent from words
// like "搜索" would be the keyword rule this design exists to avoid: it looks right
// until someone says "别搜索，直接告诉我" and the tools appear anyway.
//
// web_search is the exception and has no such condition: it is the only way a turn
// that starts with "帮我查一下最新的…" can reach the web at all, and once it runs the
// rest of the group opens on the second fact above. "No condition" is not "always
// installed": a deployment with no configured search source registers no web_search,
// and the host may still refuse the conversation. What this function decides is only
// whether a tool that is installed may be offered at this step.
func AvailableForTurn(usedTools []string, containsURL bool) bool {
	if containsURL {
		return true
	}
	for _, name := range usedTools {
		if strings.HasPrefix(name, WebToolPrefix) {
			return true
		}
	}
	return false
}
