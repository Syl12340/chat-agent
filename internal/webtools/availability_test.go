package webtools

import (
	"strings"
	"testing"
)

// The condition decides which conversations are offered a tool that opens an
// address. Both directions matter: firing too often clutters every chat, never
// firing leaves a capability nobody can reach.
func TestWebToolsFollowFactsNotIntent(t *testing.T) {
	cases := []struct {
		name        string
		used        []string
		containsURL bool
		want        bool
	}{
		{"ordinary chat", nil, false, false},
		{"the person gave an address", nil, true, true},
		{"a web tool ran this turn", []string{"web_search"}, false, true},
		{"a different web tool ran", []string{"web_fetch"}, false, true},
		{"unrelated tools only", []string{"workspace_read", "memory_search"}, false, false},
		{"both facts", []string{"web_open"}, true, true},
	}
	for _, test := range cases {
		if got := AvailableForTurn(test.used, test.containsURL); got != test.want {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}

// A prefix check has to be a prefix check: "web" alone, or a tool that merely
// contains "web", is not a web tool.
func TestWebPrefixMatchingIsExact(t *testing.T) {
	for _, name := range []string{"web", "websearch", "myweb_tool", "browse_web"} {
		if strings.HasPrefix(name, WebToolPrefix) {
			t.Errorf("%q should not count as a web tool", name)
		}
	}
	if !strings.HasPrefix("web_search", WebToolPrefix) {
		t.Fatal("web_search must count")
	}
}
