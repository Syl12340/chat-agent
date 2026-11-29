package search

import (
	"encoding/json"
	"strings"
	"testing"

	"chat-agent/internal/webtools"
)

func configuredPlugin(t *testing.T) *Plugin {
	t.Helper()
	plugin, ok := New(newClient(t)).(*Plugin)
	if !ok {
		t.Fatal("a configured client should produce the search plugin")
	}
	return plugin
}

// A search snippet is the engine's summary, not text this tool read. The payload has
// to say so, or a model repeats a summary as if it were the page.
func TestSearchPayloadSeparatesSummaryFromPageText(t *testing.T) {
	plugin := configuredPlugin(t)
	report := webtools.SearchReport{
		Outcome:      "OK",
		Query:        webtools.QueryTrace{Original: "大肥鱼", Effective: "大肥鱼"},
		Sources:      []string{"cn.bing.com"},
		Relevance:    webtools.Relevance{Matched: 1, Total: 1},
		ParseQuality: webtools.ParseExact,
	}
	results := []webtools.Result{{Title: "关于大肥鱼", URL: "https://example.org/fish", Snippet: "引擎摘要"}}

	envelope := plugin.summarize(report, results)
	if envelope.Evidence != "search_summary" {
		t.Fatalf("evidence = %q", envelope.Evidence)
	}
	if envelope.Note == "" || !strings.Contains(envelope.Note, "摘要") {
		t.Fatalf("the payload must state that snippets are summaries: %q", envelope.Note)
	}
	if !envelope.OK || envelope.Outcome != "OK" {
		t.Fatalf("a successful search must be marked ok: %+v", envelope)
	}
	if len(envelope.ReadingTools) != 3 || envelope.Next == "" {
		t.Fatalf("a search must announce the reading tools it opened: %+v", envelope.ReadingTools)
	}

	// The body of a page never appears in a search result: the only text is the
	// engine's own snippet, and there is no content field to confuse it with.
	encoded, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"content"`, `"page_id"`, `"citation"`} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("a search summary must not carry page text fields (%s): %s", forbidden, encoded)
		}
	}
	if !strings.Contains(string(encoded), "引擎摘要") {
		t.Fatal("the snippet should still be present, labelled as a summary")
	}
}

// A failed search is a result the model can branch on, not an opaque crash.
func TestFailedSearchPayloadCarriesTheNextStep(t *testing.T) {
	plugin := configuredPlugin(t)
	report := webtools.SearchReport{
		Outcome: webtools.CodeNoResults,
		Query:   webtools.QueryTrace{Original: "不存在的词", Effective: "不存在的词"},
		Failure: &webtools.Failure{Stage: webtools.StageParse, Code: webtools.CodeNoResults, Message: "found nothing"},
	}
	envelope := plugin.summarize(report, nil)
	if envelope.OK {
		t.Fatal("a failed search must not be marked ok")
	}
	if envelope.Evidence != "search_summary" {
		t.Fatalf("evidence = %q", envelope.Evidence)
	}
	if envelope.Next == "" || !strings.Contains(envelope.Next, "没查到") {
		t.Fatalf("the failure must tell the model what to do next: %q", envelope.Next)
	}
	if envelope.Results == nil {
		t.Fatal("results must be an empty list, not null")
	}
	if len(envelope.ReadingTools) != 0 {
		t.Fatal("a failed search opened no page reading")
	}
}

// Every view of an opened page names the observation it came from, so a quote taken
// from a slice, a table or a search hit can point at the version that was read.
func TestReadViewsCarryTheirObservation(t *testing.T) {
	plugin, id := exploreFixture(t)
	views := []map[string]any{
		{"page_id": id, "view": "outline"},
		{"page_id": id, "view": "links"},
		{"page_id": id, "view": "content", "offset": 0, "limit": 200},
		{"page_id": id, "view": "table", "index": 0},
		{"page_id": id, "view": "find", "query": "导数"},
	}
	for _, args := range views {
		out := readView(t, plugin, args)
		if out["evidence"] != "page_text" {
			t.Fatalf("%v: evidence = %v", args["view"], out["evidence"])
		}
		if out["citation"] != id+"@1" {
			t.Fatalf("%v: citation = %v, want %s@1", args["view"], out["citation"], id)
		}
		if out["page_id"] != id {
			t.Fatalf("%v: page_id = %v", args["view"], out["page_id"])
		}
		if out["observed_at"] != "2026-11-29T12:00:00Z" {
			t.Fatalf("%v: observed_at = %v", args["view"], out["observed_at"])
		}
	}
}

// A page read is evidence with a version. The same address read twice is two
// observations, and a citation has to name the one it came from.
func TestObservationNamesItsRevision(t *testing.T) {
	plugin := configuredPlugin(t)
	first, err := plugin.observe("session", webtools.Page{URL: "https://example.org/a", Content: "第一版", Kind: webtools.KindArticle, FetchedAt: "2026-11-29T10:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Evidence != "page_text" {
		t.Fatalf("evidence = %q", first.Evidence)
	}
	if first.Page.PageID == "" || first.Page.Revision != 1 {
		t.Fatalf("page identity missing: %+v", first.Page.PageID)
	}
	if first.Citation != first.Page.PageID+"@1" {
		t.Fatalf("citation = %q", first.Citation)
	}

	second, err := plugin.observe("session", webtools.Page{URL: "https://example.org/a", Content: "第二版", Kind: webtools.KindArticle})
	if err != nil {
		t.Fatal(err)
	}
	if second.Page.PageID != first.Page.PageID || second.Page.Revision != 2 {
		t.Fatalf("re-reading the same address should advance the revision: %+v", second.Page)
	}
	if second.Citation == first.Citation {
		t.Fatal("the citation of a new observation must differ from the old one")
	}
	// The store itself holds the numbered observation, so a later view can name it.
	entry, ok := plugin.pages.get("session", first.Page.PageID)
	if !ok || entry.revision != 2 || entry.page.PageID != first.Page.PageID || entry.page.Revision != 2 {
		t.Fatalf("stored observation is not labelled: %+v", entry)
	}
}
