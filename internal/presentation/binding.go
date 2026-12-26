package presentation

import (
	"regexp"
	"strings"
)

// Read-only host bindings: a card may write {{job.<id>.status}} or
// {{host.summary}} instead of asking the model to copy live host data into its
// context. The server resolves them immediately before a card is shown; the
// stored view keeps the placeholders so a reload always reads fresh state.
var bindingRef = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.:-]{1,80})\s*\}\}`)

// ResolveBindings replaces every {{path}} in display strings of view using
// lookup. Unknown paths become an em dash: a template must never leak to the
// UI, and a stale value would be worse than an honest blank.
func ResolveBindings(view *View, lookup func(path string) (string, bool)) {
	if view == nil || lookup == nil {
		return
	}
	view.Title = resolveBindingText(view.Title, lookup)
	view.Fallback = resolveBindingText(view.Fallback, lookup)
	resolveBindingNode(&view.Root, lookup)
}

func resolveBindingNode(node *Node, lookup func(string) (string, bool)) {
	if node == nil {
		return
	}
	node.Text = resolveBindingText(node.Text, lookup)
	node.Label = resolveBindingText(node.Label, lookup)
	node.Value = resolveBindingText(node.Value, lookup)
	node.Unit = resolveBindingText(node.Unit, lookup)
	for i := range node.Headers {
		node.Headers[i] = resolveBindingText(node.Headers[i], lookup)
	}
	for i := range node.Rows {
		for j := range node.Rows[i] {
			node.Rows[i][j] = resolveBindingText(node.Rows[i][j], lookup)
		}
	}
	for i := range node.Sliders {
		node.Sliders[i].Label = resolveBindingText(node.Sliders[i].Label, lookup)
		node.Sliders[i].Unit = resolveBindingText(node.Sliders[i].Unit, lookup)
	}
	for i := range node.Actions {
		node.Actions[i].Label = resolveBindingText(node.Actions[i].Label, lookup)
	}
	for i := range node.Children {
		resolveBindingNode(&node.Children[i], lookup)
	}
}

func resolveBindingText(text string, lookup func(string) (string, bool)) string {
	if !strings.Contains(text, "{{") {
		return text
	}
	return bindingRef.ReplaceAllStringFunc(text, func(match string) string {
		path := bindingRef.FindStringSubmatch(match)[1]
		value, ok := lookup(path)
		if !ok {
			return "—"
		}
		value = strings.TrimSpace(value)
		runes := []rune(value)
		if len(runes) > 240 {
			value = string(runes[:240]) + "…"
		}
		return value
	})
}
