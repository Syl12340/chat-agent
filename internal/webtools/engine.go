package webtools

import (
	"encoding/base64"
	"net/url"
	"strings"

	xhtml "golang.org/x/net/html"
)

// A search source used to be one fixed regular expression over one page. That fused
// the engine and the parser into the same thing: a markup change needed a code
// change, a second source was impossible, and a page that stopped matching could
// only be reported as "the request failed" — the same message as a network error and
// as an honest empty answer.
//
// The interface below separates them. An Engine knows how to ask one public results
// page and how to read the HTML that comes back; the client keeps the transport, the
// boundary, the failure classification and the record of what was actually sent.
type Engine interface {
	// Name identifies the engine family in a diagnostic, e.g. "bing".
	Name() string
	// ParseVersion moves whenever Parse starts reading a different HTML shape, so an
	// observation can say which reader produced it.
	ParseVersion() string
	// Requests returns the ways this engine may be asked, best first. The client
	// moves to the next variant only when the previous one honestly found nothing,
	// so a changed request is recorded instead of being silently different.
	Requests(query string) []EngineRequest
	// Parse reads one results page. An empty ParseResult is a legitimate answer: the
	// classification of *why* it was empty belongs to the client, which sees the same
	// page for every engine.
	Parse(base *url.URL, body string) (ParseResult, error)
}

// EngineRequest is one way to ask an engine about a query.
type EngineRequest struct {
	// Params are engine options added to the results URL: index, market, result
	// count. They are never the user's words — the query itself is q, unchanged.
	Params url.Values
	// Note says why this variant exists, and is copied into the search trace so a
	// later request is explainable rather than mysterious.
	Note string
}

// ParseResult is what one read of a results page yielded, including how it went.
type ParseResult struct {
	Results []Result
	// Containers is how many result blocks the engine recognised, whether or not a
	// usable link sat inside them. It separates "the page shape changed" from "this
	// page carries no result blocks at all".
	Containers int
	// Quality says how much of the extraction was structural inference rather than a
	// known shape: "exact" for an engine adapter, "heuristic" for the fallback.
	Quality string
}

const (
	// ParseExact is an adapter reading the shape it was written for.
	ParseExact = "exact"
	// ParseHeuristic is the structural fallback: heading links on a page that looks
	// like results, with no promise about the site's own markup.
	ParseHeuristic = "heuristic"
)

// engineFor picks the adapter that knows a configured endpoint's own conventions:
// which options change what it returns, and how it wraps a result link.
func engineFor(endpoint *url.URL) Engine {
	host := strings.ToLower(endpoint.Hostname())
	switch {
	case host == "bing.com" || strings.HasSuffix(host, ".bing.com"):
		return bingEngine{}
	case host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com"):
		return duckDuckGoEngine{}
	default:
		return htmlEngine{}
	}
}

// adaptersFor is the parsing chain for one page, most specific first. A configured
// endpoint is often a mirror or a proxy in front of an engine — the host then says
// nothing about the markup — so the known adapters are tried on the body itself and
// the structural fallback is last. Only the adapter that actually extracts something
// is reported, which is why the report names the engine that read the page rather
// than the host it came from.
func adaptersFor(endpoint *url.URL) []Engine {
	primary := engineFor(endpoint)
	chain := []Engine{primary}
	for _, candidate := range []Engine{bingEngine{}, duckDuckGoEngine{}, htmlEngine{}} {
		if candidate.Name() != primary.Name() {
			chain = append(chain, candidate)
		}
	}
	return chain
}

// --- Bing -------------------------------------------------------------------

type bingEngine struct{}

func (bingEngine) Name() string         { return "bing" }
func (bingEngine) ParseVersion() string { return "dom-2" }

// Requests asks for the English index on Latin queries, which is what the previous
// implementation did for a real reason: without it Bing served unrelated popular
// pages to this host. It is a fallback rather than a rule because the engine can also
// answer that request with a lie ("There are no results") while the same query
// without the flag returns ten blocks — the client retries the second variant only
// when the first honestly found nothing, and records that it did.
func (bingEngine) Requests(query string) []EngineRequest {
	if latinQuery(query) {
		return []EngineRequest{
			{Params: url.Values{"ensearch": {"1"}}, Note: "请求英文索引"},
			{Params: url.Values{}, Note: "去掉英文索引限制后重试"},
		}
	}
	return []EngineRequest{{Params: url.Values{}}}
}

func (bingEngine) Parse(base *url.URL, body string) (ParseResult, error) {
	out := ParseResult{Quality: ParseExact}
	root, err := parseDocument(body)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	eachElement(root, func(node *xhtml.Node) {
		if len(out.Results) >= maxResults || !hasClass(node, "b_algo") {
			return
		}
		out.Containers++
		anchor := firstAnchorUnder(node, "h1", "h2", "h3")
		if anchor == nil {
			return
		}
		title := inlineText(anchor)
		if title == "" {
			// A block with no heading text is page furniture, not a candidate; the
			// earlier single-regex form could borrow the next block's heading here.
			return
		}
		target, ok := resultTarget(base, attr(anchor, "href"), unwrapBingLink)
		if !ok || seen[target] {
			return
		}
		seen[target] = true
		out.Results = append(out.Results, Result{
			Title:   bounded(title, 512),
			URL:     target,
			Snippet: bounded(textBelow(node, title), 2048),
		})
	})
	return out, nil
}

// unwrapBingLink resolves the engine's own redirect wrapper. Bing returns
// /ck/a?...&u=a1<base64url> where the payload is the target; following the wrapper
// would spend a hop on a tracking redirect instead of on the result.
func unwrapBingLink(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if !(host == "bing.com" || strings.HasSuffix(host, ".bing.com")) || !strings.HasPrefix(u.Path, "/ck/a") {
		return ""
	}
	payload := strings.TrimPrefix(u.Query().Get("u"), "a1")
	if payload == "" {
		return ""
	}
	if pad := len(payload) % 4; pad != 0 {
		payload += strings.Repeat("=", 4-pad)
	}
	blob, err := base64.URLEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}
	return string(blob)
}

// --- DuckDuckGo -------------------------------------------------------------

type duckDuckGoEngine struct{}

func (duckDuckGoEngine) Name() string         { return "duckduckgo" }
func (duckDuckGoEngine) ParseVersion() string { return "dom-1" }

func (duckDuckGoEngine) Requests(string) []EngineRequest {
	return []EngineRequest{{Params: url.Values{}}}
}

func (duckDuckGoEngine) Parse(base *url.URL, body string) (ParseResult, error) {
	out := ParseResult{Quality: ParseExact}
	root, err := parseDocument(body)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	eachElement(root, func(node *xhtml.Node) {
		if len(out.Results) >= maxResults || !hasClass(node, "result") || hasClass(node, "result--ad") {
			return
		}
		out.Containers++
		anchor := firstAnchorWithClass(node, "result__a")
		if anchor == nil {
			return
		}
		title := inlineText(anchor)
		if title == "" {
			return
		}
		target, ok := resultTarget(base, attr(anchor, "href"), unwrapDuckDuckGoLink)
		if !ok || seen[target] {
			return
		}
		seen[target] = true
		out.Results = append(out.Results, Result{
			Title:   bounded(title, 512),
			URL:     target,
			Snippet: bounded(elementTextByClass(node, "result__snippet"), 2048),
		})
	})
	return out, nil
}

// unwrapDuckDuckGoLink resolves the /l/?uddg= wrapper: the target is the query value,
// and the wrapper only exists to count the click.
func unwrapDuckDuckGoLink(u *url.URL) string {
	return u.Query().Get("uddg")
}

// --- Structural fallback ----------------------------------------------------

// htmlEngine reads a page it was not written for. A result list nearly always puts
// its title in a heading whose link is the result, so that structure is what it
// trusts; everything else it reports as inference. It exists so a newly configured
// public source is usable without a code change, not so that any guess is presented
// as knowledge.
type htmlEngine struct{}

func (htmlEngine) Name() string         { return "html" }
func (htmlEngine) ParseVersion() string { return "structure-1" }

func (htmlEngine) Requests(string) []EngineRequest {
	return []EngineRequest{{Params: url.Values{}}}
}

func (htmlEngine) Parse(base *url.URL, body string) (ParseResult, error) {
	out := ParseResult{Quality: ParseHeuristic}
	root, err := parseDocument(body)
	if err != nil {
		return out, err
	}
	seen := map[string]bool{}
	eachElement(root, func(node *xhtml.Node) {
		if len(out.Results) >= maxResults {
			return
		}
		switch strings.ToLower(node.Data) {
		case "h2", "h3", "h4":
		default:
			return
		}
		if withinChrome(node) {
			return
		}
		out.Containers++
		anchor := firstAnchorUnder(node, "h1", "h2", "h3", "h4")
		if anchor == nil {
			return
		}
		title := inlineText(anchor)
		if len([]rune(title)) < 2 {
			return
		}
		target, ok := resultTarget(base, attr(anchor, "href"), nil)
		if !ok || seen[target] {
			return
		}
		seen[target] = true
		out.Results = append(out.Results, Result{
			Title:   bounded(title, 512),
			URL:     target,
			Snippet: bounded(textBelow(containerOf(node), title), 2048),
		})
	})
	if len(out.Results) < minHeuristicResults {
		// A structural guess that finds fewer than a couple of candidates is not
		// evidence of anything; reporting it as parsed results would hide a source
		// this reader cannot actually read.
		return ParseResult{Quality: ParseHeuristic, Containers: out.Containers}, nil
	}
	return out, nil
}

const (
	// minHeuristicResults is how many heading links make a page look like a result
	// list rather than an article with a couple of headings.
	minHeuristicResults = 3
	maxResults          = 20
)

// --- DOM helpers ------------------------------------------------------------

// parseDocument builds the tree once. A body that cannot be parsed is a structural
// problem, not an empty answer.
func parseDocument(body string) (*xhtml.Node, error) {
	root, err := xhtml.Parse(strings.NewReader(body))
	if err != nil {
		return nil, failure(StageParse, CodeSearchParseFailed, "the results page is not markup this reader can parse")
	}
	return root, nil
}

// eachElement visits element nodes in document order.
func eachElement(root *xhtml.Node, visit func(*xhtml.Node)) {
	var walk func(*xhtml.Node)
	walk = func(node *xhtml.Node) {
		if node.Type == xhtml.ElementNode {
			visit(node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
}

// classTokens splits the class attribute the way the HTML parser means it: one
// attribute holding several whitespace-separated tokens, in any quoting style.
func classTokens(node *xhtml.Node) []string {
	return strings.Fields(attr(node, "class"))
}

func hasClass(node *xhtml.Node, token string) bool {
	for _, value := range classTokens(node) {
		if strings.EqualFold(value, token) {
			return true
		}
	}
	return false
}

// withinChrome reports a node inside navigation, footer or a form: those contain
// links, and none of them is a search result.
func withinChrome(node *xhtml.Node) bool {
	for current := node.Parent; current != nil; current = current.Parent {
		if current.Type != xhtml.ElementNode {
			continue
		}
		switch strings.ToLower(current.Data) {
		case "nav", "footer", "aside", "form", "menu":
			return true
		}
	}
	return false
}

// firstAnchorUnder returns the first anchor inside the first matching heading
// descendant, which is where a result list puts its title.
func firstAnchorUnder(node *xhtml.Node, headings ...string) *xhtml.Node {
	var found *xhtml.Node
	var walk func(*xhtml.Node) bool
	walk = func(current *xhtml.Node) bool {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == xhtml.ElementNode {
				name := strings.ToLower(child.Data)
				for _, heading := range headings {
					if name != heading {
						continue
					}
					if anchor := firstAnchor(child); anchor != nil {
						found = anchor
						return true
					}
				}
			}
			if walk(child) {
				return true
			}
		}
		return false
	}
	if node.Type == xhtml.ElementNode {
		for _, heading := range headings {
			if strings.EqualFold(node.Data, heading) {
				if anchor := firstAnchor(node); anchor != nil {
					return anchor
				}
			}
		}
	}
	walk(node)
	return found
}

// firstAnchor returns the first anchor with a non-blank href inside a subtree.
func firstAnchor(node *xhtml.Node) *xhtml.Node {
	var found *xhtml.Node
	eachElement(node, func(current *xhtml.Node) {
		if found != nil || !strings.EqualFold(current.Data, "a") {
			return
		}
		if strings.TrimSpace(attr(current, "href")) != "" {
			found = current
		}
	})
	return found
}

func firstAnchorWithClass(node *xhtml.Node, token string) *xhtml.Node {
	var found *xhtml.Node
	eachElement(node, func(current *xhtml.Node) {
		if found == nil && strings.EqualFold(current.Data, "a") && hasClass(current, token) {
			found = current
		}
	})
	return found
}

// textBelow is the nearest paragraph inside a result block, with the title removed
// when no paragraph exists. A snippet is the engine's summary of the page, so it is
// kept as its own field and never merged into read text.
func textBelow(container *xhtml.Node, title string) string {
	if container == nil {
		return ""
	}
	title = collapseWhitespace(title)
	var snippet string
	eachElement(container, func(current *xhtml.Node) {
		if snippet != "" || !strings.EqualFold(current.Data, "p") {
			return
		}
		snippet = inlineText(current)
	})
	if snippet != "" {
		return snippet
	}
	whole := inlineText(container)
	if title != "" {
		whole = strings.TrimSpace(strings.Replace(whole, title, "", 1))
	}
	return whole
}

func elementTextByClass(node *xhtml.Node, token string) string {
	var text string
	eachElement(node, func(current *xhtml.Node) {
		if text == "" && hasClass(current, token) {
			text = inlineText(current)
		}
	})
	return text
}

// containerOf climbs to the block that holds one result, so a snippet can be read
// from the same block as the title.
func containerOf(node *xhtml.Node) *xhtml.Node {
	for current := node.Parent; current != nil; current = current.Parent {
		if current.Type != xhtml.ElementNode {
			continue
		}
		switch strings.ToLower(current.Data) {
		case "div", "li", "article", "section", "td":
			return current
		}
	}
	return node
}

// inlineText flattens one element without inventing spaces between its children.
// Inline emphasis inside a title is markup, not a word break: inserting a space
// turned "真正的标题" into "真正的 标题", and a CJK title has no space to put there.
func inlineText(node *xhtml.Node) string {
	var out strings.Builder
	var walk func(*xhtml.Node)
	walk = func(current *xhtml.Node) {
		if current.Type == xhtml.TextNode {
			out.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return collapseWhitespace(out.String())
}

// resultTarget turns one href from a results page into an address this tool could
// actually open: absolute, HTTPS, without credentials, and without a fragment
// (a fragment is a position inside a page, not a destination). The engine's own
// tracking wrapper is unwrapped first.
func resultTarget(base *url.URL, href string, unwrap func(*url.URL) string) (string, bool) {
	reference, err := url.Parse(strings.TrimSpace(strings.ReplaceAll(href, "&amp;", "&")))
	if err != nil || reference.Host == "" && reference.Scheme == "" && reference.Path == "" {
		return "", false
	}
	reference.Fragment, reference.RawFragment = "", ""
	resolved := base.ResolveReference(reference)
	if unwrap != nil && base.Scheme != "" {
		if target := unwrap(resolved); target != "" {
			parsed, err := url.Parse(strings.TrimSpace(target))
			if err != nil {
				return "", false
			}
			resolved = parsed
		}
	}
	parsed, err := parseURL(resolved.String())
	if err != nil {
		return "", false
	}
	return parsed.String(), true
}
