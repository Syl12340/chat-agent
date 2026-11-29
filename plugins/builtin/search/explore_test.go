package search

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"chat-agent/internal/probe"
	"chat-agent/internal/webtools"
)

func exploreFixture(t *testing.T) (*Plugin, string) {
	t.Helper()
	plugin := &Plugin{pages: new(webtools.ObservationStore)}
	page := webtools.ParsePage("https://example.edu/courses", []byte(`<html><head><title>课程目录</title></head><body>
<h1>课程目录</h1>
<p>按学期排列。</p>
<h2>第一学期</h2>
<table><tr><th>课程</th><th>学分</th></tr><tr><td>数学分析</td><td>5</td></tr></table>
<ul>
<li><a href="/lesson/1">第一课 极限</a></li>
<li><a href="/lesson/2">第二课 导数</a></li>
<li><a href="/notice">教务公告</a></li>
</ul>
</body></html>`), false)
	page.RequestedURL = page.URL
	page.FetchedAt = "2026-11-29T12:00:00Z"
	id, _ := plugin.pages.Put("", page)
	if id == "" {
		t.Fatal("a page handle should be allocated")
	}
	return plugin, id
}

func readView(t *testing.T, plugin *Plugin, args map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	result, err := plugin.readPage(context.Background(), raw)
	if err != nil {
		t.Fatalf("read %v: %v", args, err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("read %v returned unparsable output: %v", args, err)
	}
	return out
}

// The point of a handle is asking one question at a time about the same page.
func TestReadPagesAnswersViewsOfOneObservation(t *testing.T) {
	plugin, id := exploreFixture(t)

	outline := readView(t, plugin, map[string]any{"page_id": id, "view": "outline"})
	if outline["title"] != "课程目录" {
		t.Fatalf("outline title = %v", outline["title"])
	}
	headings, ok := outline["headings"].([]any)
	if !ok || len(headings) == 0 {
		t.Fatalf("outline lost the headings: %v", outline["headings"])
	}

	outlineAgain := readView(t, plugin, map[string]any{"page_id": id, "view": "outline"})
	if count, _ := outlineAgain["table_count"].(float64); count != 1 {
		t.Fatalf("table count = %v", outlineAgain["table_count"])
	}
	refs, ok := outlineAgain["tables"].([]any)
	if !ok || len(refs) != 1 {
		t.Fatalf("outline should list the tables with references: %v", outlineAgain["tables"])
	}
	if r, _ := refs[0].(map[string]any)["ref"].(string); r == "" {
		t.Fatal("a table reference must be issued")
	}

	links := readView(t, plugin, map[string]any{"page_id": id, "view": "links"})
	if count, _ := links["link_count"].(float64); count != 3 {
		t.Fatalf("link count = %v", links["link_count"])
	}
}

// Filtering is how a model finds the one link it wants on a busy page.
func TestReadLinksCanBeFiltered(t *testing.T) {
	plugin, id := exploreFixture(t)
	out := readView(t, plugin, map[string]any{"page_id": id, "view": "links", "filter": "公告"})
	links, ok := out["links"].([]any)
	if !ok || len(links) != 1 {
		t.Fatalf("filter should narrow to one link, got %v", out["links"])
	}
	first, _ := links[0].(map[string]any)
	if first["url"] != "https://example.edu/notice" {
		t.Fatalf("filtered link url = %v", first["url"])
	}
}

// A long page is read in slices, and the caller is told where to continue.
func TestReadContentPagesThroughTheText(t *testing.T) {
	plugin, id := exploreFixture(t)
	first := readView(t, plugin, map[string]any{"page_id": id, "view": "content", "offset": 0, "limit": 200})
	next, _ := first["next_offset"].(float64)
	more, _ := first["more"].(bool)
	if next <= 0 || !more {
		t.Fatalf("first slice should report where to continue: %v", first)
	}
	second := readView(t, plugin, map[string]any{"page_id": id, "view": "content", "offset": int(next), "limit": 200})
	if second["offset"] == first["offset"] {
		t.Fatalf("second slice must start further in: %v", second["offset"])
	}
	slice, _ := second["content"].(string)
	if strings.TrimSpace(slice) == "" {
		t.Fatal("a continuation slice must carry text")
	}
}

// A handle from another conversation, or one already dropped, is not silently
// re-fetched: the caller named something this conversation does not hold.
func TestUnknownPageHandleIsReported(t *testing.T) {
	plugin := &Plugin{pages: new(webtools.ObservationStore)}
	_, err := plugin.readPage(context.Background(), json.RawMessage(`{"page_id":"pdeadbeef","view":"outline"}`))
	if err == nil || !strings.Contains(err.Error(), "again") {
		t.Fatalf("unknown handle = %v, want a message telling the caller to open it again", err)
	}
}

// The per-conversation budget exists so a model that keeps opening pages instead
// of reading them feels the limit.
func TestPageStoreDropsTheOldestHandle(t *testing.T) {
	store := new(webtools.ObservationStore)
	// Distinct addresses on purpose: re-opening the same one reuses its handle
	// instead of adding an entry, which is a different behaviour with its own test.
	first, _ := store.Put("s", webtools.Page{URL: "https://example.edu/0", Content: "x", Kind: webtools.KindArticle, Parse: "good"})
	if first == "" {
		t.Fatal("expected a handle")
	}
	for i := 0; i < webtools.MaxObservationsPerSession; i++ {
		page := webtools.Page{URL: "https://example.edu/" + strconv.Itoa(i+1), Content: "x", Kind: webtools.KindArticle, Parse: "good"}
		if id, _ := store.Put("s", page); id == "" {
			t.Fatal("expected a handle")
		}
	}
	if _, ok := store.Get("s", first); ok {
		t.Fatal("the oldest page should have been dropped")
	}
	if _, ok := store.Get("other", first); ok {
		t.Fatal("pages must not leak between conversations")
	}
}

// A reference has to survive being written down and read back, or the model cannot
// carry one between calls.
func TestReferenceCarriesItsObservation(t *testing.T) {
	value := webtools.PageReference("pabc", 3, "link-2")
	pageID, revision, local, ok := webtools.SplitPageReference(value)
	if !ok || pageID != "pabc" || revision != 3 || local != "link-2" {
		t.Fatalf("webtools.SplitPageReference(%q) = %q/%d/%q ok=%v", value, pageID, revision, local, ok)
	}
	for _, bad := range []string{"", "pabc", "pabc@", "pabc@0.x", "pabc@x.y", "p@2.z", "pabc@2"} {
		if _, _, _, ok := webtools.SplitPageReference(bad); ok {
			t.Fatalf("%q should not parse as a reference", bad)
		}
	}
}

// Re-opening the same address keeps the handle and bumps the revision. Two entries
// for one address would let a reference to the old observation resolve against new
// content.
func TestReopeningAnAddressBumpsTheRevision(t *testing.T) {
	store := new(webtools.ObservationStore)
	first := webtools.Page{URL: "https://example.edu/a", Content: "first", Kind: webtools.KindArticle}
	id, revision := store.Put("s", first)
	if id == "" || revision != 1 {
		t.Fatalf("first put = %q rev %d", id, revision)
	}
	second := webtools.Page{URL: "https://example.edu/a", Content: "second", Kind: webtools.KindArticle}
	againID, againRevision := store.Put("s", second)
	if againID != id {
		t.Fatalf("the same address got a new handle %q, want %q", againID, id)
	}
	if againRevision != 2 {
		t.Fatalf("revision = %d, want 2", againRevision)
	}
	entry, _ := store.Get("s", id)
	if entry.Content != "second" {
		t.Fatalf("the store still holds the old body: %q", entry.Content)
	}
}

// A caller that assumed an older revision must be told, not answered from content
// it never saw.
func TestStaleRevisionIsRefused(t *testing.T) {
	plugin, id := exploreFixture(t)
	if _, err := plugin.pageFor("", id, 1); err != nil {
		t.Fatalf("the current revision should be readable: %v", err)
	}
	_, err := plugin.pageFor("", id, 2)
	if err == nil {
		t.Fatal("a newer revision must not be readable")
	}
	if !strings.Contains(err.Error(), "STALE_REF") {
		t.Fatalf("the refusal should name STALE_REF, got %v", err)
	}
	// Omitting the revision means "whatever is current", which stays allowed.
	if _, err := plugin.pageFor("", id, 0); err != nil {
		t.Fatalf("omitting the revision should read the current one: %v", err)
	}
}

func TestFindReturnsHitsWithOffsets(t *testing.T) {
	plugin, id := exploreFixture(t)
	raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "find", "query": "导数"})
	result, err := plugin.readPage(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatal(err)
	}
	if count, _ := out["hit_count"].(float64); count < 1 {
		t.Fatalf("expected a hit for 导数: %v", out)
	}
	hits, _ := out["matches"].([]any)
	first, _ := hits[0].(map[string]any)
	if text, _ := first["text"].(string); !strings.Contains(text, "导数") {
		t.Fatalf("hit context = %v", first["text"])
	}
	if _, ok := first["offset"].(float64); !ok {
		t.Fatal("a hit must carry the offset to read from")
	}
	// A phrase that is not there is an empty result, not an error.
	raw, _ = json.Marshal(map[string]any{"page_id": id, "view": "find", "query": "不存在的词"})
	result, err = plugin.readPage(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	out = map[string]any{}
	_ = json.Unmarshal([]byte(result.Output), &out)
	if count, _ := out["hit_count"].(float64); count != 0 {
		t.Fatalf("expected no hits, got %v", out)
	}
}

// Following a reference from before the page changed would land on whatever is
// there now, which is exactly the confusion the revision prevents.
func TestFollowRefusesAStaleReference(t *testing.T) {
	plugin, id := exploreFixture(t)
	stale := webtools.PageReference(id, 1, "0")
	// Re-open the same address so the observation advances.
	page := webtools.Page{URL: "https://example.edu/courses", Content: "changed", Kind: webtools.KindArticle}
	plugin.pages.Put("", page)
	raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "links", "ref": stale})
	_, err := plugin.readPage(context.Background(), raw)
	if err == nil || !strings.Contains(err.Error(), "STALE_REF") {
		t.Fatalf("a reference from the previous revision must be refused, got %v", err)
	}
}

// The table reference and the index must resolve to the same table.
func TestTableResolvesByReferenceAndByIndex(t *testing.T) {
	plugin, id := exploreFixture(t)
	verse := webtools.PageReference(id, 1, "0")
	raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "table", "ref": verse})
	byRef, err := plugin.readPage(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(map[string]any{"page_id": id, "view": "table", "index": 0})
	byIndex, err := plugin.readPage(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if byRef.Output != byIndex.Output {
		t.Fatalf("ref and index disagree:\n%s\n%s", byRef.Output, byIndex.Output)
	}
	if !strings.Contains(byIndex.Output, "数学分析") {
		t.Fatalf("the table rows are missing: %s", byIndex.Output)
	}
	// A reference to a table that is not there is stale, not a crash.
	raw, _ = json.Marshal(map[string]any{"page_id": id, "view": "table", "index": 9})
	if _, err := plugin.readPage(context.Background(), raw); err == nil {
		t.Fatal("a missing table must be reported")
	}
}

// The schema the model sees is the gate the executor checks, and a view the handler
// supports but the schema rejects never reaches the handler at all. Merging three
// tools into one is only a working merge if every view survives that gate.
func TestReadToolSchemaAdmitsEveryView(t *testing.T) {
	plugin, id := exploreFixture(t)
	schema := plugin.readTool().Parameters
	pageRef := id + "@1.0"
	cases := map[string]string{
		"outline":      `{"page_id":"` + id + `","view":"outline"}`,
		"links":        `{"page_id":"` + id + `","view":"links"}`,
		"links+filter": `{"page_id":"` + id + `","view":"links","filter":"课程"}`,
		"content":      `{"page_id":"` + id + `","view":"content","offset":0,"limit":400}`,
		"table+index":  `{"page_id":"` + id + `","view":"table","index":0}`,
		"table+ref":    `{"page_id":"` + id + `","view":"table","ref":"` + pageRef + `"}`,
		"find":         `{"page_id":"` + id + `","view":"find","query":"导数"}`,
		"follow":       `{"page_id":"` + id + `","view":"links","ref":"` + pageRef + `"}`,
		"revision":     `{"page_id":"` + id + `","view":"content","revision":1,"offset":0}`,
	}
	for name, raw := range cases {
		if err := probe.ValidateArguments(schema, json.RawMessage(raw)); err != nil {
			t.Errorf("%s should be admitted: %v", name, err)
		}
	}
	// The schema is closed: a view nobody implements must still be refused, so the
	// error names the call instead of reaching a handler that guesses.
	if err := probe.ValidateArguments(schema, json.RawMessage(`{"page_id":"`+id+`","view":"screenshot"}`)); err == nil {
		t.Fatal("an unknown view must be refused by the schema")
	}
	if err := probe.ValidateArguments(schema, json.RawMessage(`{"page_id":"`+id+`","view":"find","nonsense":1}`)); err == nil {
		t.Fatal("an unknown field must be refused by the schema")
	}
}

// next_offset from a call must be a valid offset for the next one, including at the
// very end: that is where indexing the content would run past it.
func TestContentPagingEndsCleanly(t *testing.T) {
	plugin, id := exploreFixture(t)
	offset := 0
	for i := 0; i < 20; i++ {
		raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "content", "offset": offset, "limit": 200})
		result, err := plugin.readPage(context.Background(), raw)
		if err != nil {
			t.Fatalf("offset %d: %v", offset, err)
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
			t.Fatal(err)
		}
		next, _ := out["next_offset"].(float64)
		if eof, _ := out["eof"].(bool); eof {
			// eof means "this slice reaches the end", so the last page still carries
			// text; what it must not do is claim there is more.
			if more, _ := out["more"].(bool); more {
				t.Fatal("a finished read cannot also report more")
			}
			if int(next) < offset {
				t.Fatalf("eof next_offset %v went backwards from %d", next, offset)
			}
			return
		}
		if int(next) <= offset {
			t.Fatalf("offset %d did not advance (next %v)", offset, next)
		}
		offset = int(next)
	}
	t.Fatal("paging never reached the end")
}

// An offset past the end is the end, not a panic: a client that resumes with a stale
// offset must get an answer.
func TestContentPastTheEndIsEmptyNotACrash(t *testing.T) {
	plugin, id := exploreFixture(t)
	for _, offset := range []int{1 << 20, 1 << 30} {
		raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "content", "offset": offset})
		result, err := plugin.readPage(context.Background(), raw)
		if err != nil {
			t.Fatalf("offset %d: %v", offset, err)
		}
		var out map[string]any
		_ = json.Unmarshal([]byte(result.Output), &out)
		if eof, _ := out["eof"].(bool); !eof {
			t.Fatalf("offset %d should report eof", offset)
		}
	}
}

// A slice must not split a multi-byte character: both halves would lose it.
func TestContentPagingNeverSplitsACharacter(t *testing.T) {
	store := new(webtools.ObservationStore)
	// Four-byte runes are the case where a naive byte limit lands mid-character.
	content := strings.Repeat("🐟", 400)
	id, _ := store.Put("", webtools.Page{URL: "https://example.edu/emoji", Content: content, Kind: webtools.KindArticle})
	plugin := &Plugin{pages: store}
	seen := strings.Builder{}
	offset := 0
	for i := 0; i < 60; i++ {
		raw, _ := json.Marshal(map[string]any{"page_id": id, "view": "content", "offset": offset, "limit": 200})
		result, err := plugin.readPage(context.Background(), raw)
		if err != nil {
			t.Fatalf("offset %d: %v", offset, err)
		}
		var out map[string]any
		_ = json.Unmarshal([]byte(result.Output), &out)
		piece, _ := out["content"].(string)
		if !utf8.ValidString(piece) {
			t.Fatalf("offset %d returned a partial character", offset)
		}
		seen.WriteString(piece)
		if eof, _ := out["eof"].(bool); eof {
			break
		}
		next, _ := out["next_offset"].(float64)
		if int(next) <= offset {
			t.Fatalf("offset %d stalled", offset)
		}
		offset = int(next)
	}
	if seen.String() != content {
		t.Fatalf("paging lost or duplicated text: got %d runes, want %d", len([]rune(seen.String())), len([]rune(content)))
	}
}
