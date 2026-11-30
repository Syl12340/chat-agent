package webscript

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"chat-agent/internal/webtools"
)

const homeURL = "https://example.com/catalog/"

// homeHTML is a small site fixture: a title, a heading, relative and absolute links,
// and a table with a header row. It goes through the real parser, so the plan reads
// what a real page would produce rather than a hand-built Page.
const homeHTML = `<html><head><title>课程目录</title></head><body>
<h1>2026 年春季课程</h1>
<p>下面是本学期开设的课程目录，供同学查询。</p>
<ul>
<li><a href="/course/algorithms">算法设计</a></li>
<li><a href="/course/compilers">编译原理</a></li>
<li><a href="https://example.com/course/networks">计算机网络</a></li>
</ul>
<table><caption>选课人数</caption>
<tr><th>课程</th><th>学分</th><th>人数</th></tr>
<tr><td>算法设计</td><td>4</td><td>120</td></tr>
<tr><td>编译原理</td><td>3</td><td>45</td></tr>
</table>
<p>更多信息请联系教务办公室。</p>
</body></html>`

// fakeSource is the static backend for tests. It parses fixture HTML with the real
// page parser, so a plan is exercised against the same object model the production
// client produces.
type fakeSource struct {
	mu       sync.Mutex
	pages    map[string]string
	failures map[string]error
	results  []webtools.Result
	fetches  int
	searches int
	onFetch  func(url string)
	blocked  string
}

func newFakeSource() *fakeSource {
	return &fakeSource{
		pages:    map[string]string{homeURL: homeHTML},
		failures: map[string]error{},
		results: []webtools.Result{
			{Title: "课程目录", URL: homeURL, Snippet: "2026 年春季课程目录"},
			{Title: "无关结果", URL: "https://example.com/other", Snippet: "别的内容"},
		},
	}
}

func (f *fakeSource) Fetch(ctx context.Context, url string) (webtools.Page, error) {
	f.mu.Lock()
	f.fetches++
	body, exists := f.pages[url]
	failure := f.failures[url]
	hook, blocked := f.onFetch, f.blocked
	f.mu.Unlock()
	if hook != nil {
		hook(url)
	}
	if blocked == url {
		<-ctx.Done()
		return webtools.Page{}, ctx.Err()
	}
	if failure != nil {
		return webtools.Page{}, failure
	}
	if !exists {
		return webtools.Page{}, &webtools.Failure{Stage: webtools.StageStatus, Code: webtools.CodeNotFound, Message: "the page does not exist", Status: 404}
	}
	return webtools.ParsePage(url, []byte(body), false), nil
}

func (f *fakeSource) Search(context.Context, string) ([]webtools.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches++
	return f.results, nil
}

func (f *fakeSource) SearchEnabled() bool { return true }

func (f *fakeSource) fetchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetches
}

// testPath mirrors the workspace plugin's path filter. The production handler passes
// the real one in; this copy exists so the package can be tested without importing
// the plugin that owns it.
func testPath(path string) bool {
	if path == "." {
		return true
	}
	if !fs.ValidPath(path) || len(path) > 256 || strings.ContainsAny(path, "\\:\x00") {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

func newEnv(t *testing.T) (*Environment, *fakeSource, string) {
	t.Helper()
	root := t.TempDir()
	handle, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	source := newFakeSource()
	return &Environment{
		Runtime: NewRuntime(),
		Source:  source,
		Files:   NewWorkspaceFS(handle, testPath, nil),
		Session: "conversation-test",
		Now:     func() time.Time { return time.Unix(1700000000, 0) },
	}, source, root
}

func runRequest(t *testing.T, env *Environment, request Request) Envelope {
	t.Helper()
	envelope, err := runRaw(t, env, request)
	if err != nil {
		t.Fatal(err)
	}
	return envelope
}

func runRaw(t *testing.T, env *Environment, request Request) (Envelope, error) {
	t.Helper()
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseRequest(raw)
	if err != nil {
		return Envelope{}, err
	}
	return env.Run(context.Background(), parsed)
}

func mustOutput(t *testing.T, envelope Envelope) map[string]any {
	t.Helper()
	output, err := envelope.Output(16 << 10)
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(output), &view); err != nil {
		t.Fatalf("the model view is not JSON: %v\n%s", err, output)
	}
	return view
}

func object(t *testing.T, value any) map[string]any {
	t.Helper()
	out, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected an object, got %T", value)
	}
	return out
}

func list(t *testing.T, value any) []any {
	t.Helper()
	out, ok := value.([]any)
	if !ok {
		t.Fatalf("expected a list, got %T", value)
	}
	return out
}

// asInt reads a number out of a result map. The envelope is produced in Go, so a
// number is an int here, while the model sees it through JSON; both are valid.
func asInt(t *testing.T, value any) int {
	t.Helper()
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			t.Fatalf("expected an integer, got %q", typed)
		}
		return int(parsed)
	}
	t.Fatalf("expected a number, got %T", value)
	return 0
}

// The acceptance flow, in one call: open, read, list links, take the table, export it.
// This is the capability the old web_exec could only reach by spending a tool call per
// look and bringing its own shell command.
func TestOnePlanOpensReadsLinksAndExports(t *testing.T) {
	env, source, root := newEnv(t)
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageContent, From: "home", Limit: 2000, As: "body"},
		{Op: OpPageLinks, From: "home", As: "nav"},
		{Op: OpPageTable, From: "home", Index: 0, As: "rows"},
		{Op: OpDataTake, From: "rows", Offset: 1, Limit: 1, As: "busiest"},
		{Op: OpExport, From: "rows", Name: "exports/enroll.csv"},
	}})
	if !envelope.OK || envelope.Status != StatusSucceeded {
		t.Fatalf("status=%s ok=%v failure=%+v", envelope.Status, envelope.OK, envelope.Failure)
	}
	if source.fetchCount() != 1 {
		t.Fatalf("one open should be one fetch, got %d", source.fetchCount())
	}
	if len(envelope.Sources) != 1 || envelope.Sources[0].URL != homeURL || envelope.Sources[0].PageID == "" {
		t.Fatalf("provenance was not recorded: %+v", envelope.Sources)
	}
	if envelope.Budget == nil || envelope.Budget.StepsUsed != 6 || envelope.Budget.FetchesUsed != 1 {
		t.Fatalf("budget does not describe the plan: %+v", envelope.Budget)
	}

	home := object(t, envelope.Results["home"])
	if home["title"] != "课程目录" || home["kind"] != webtools.KindTable && home["kind"] != webtools.KindIndex && home["kind"] != webtools.KindArticle {
		t.Fatalf("the handle does not describe the page: %+v", home)
	}
	if pageID, _ := home["page_id"].(string); pageID == "" {
		t.Fatal("the handle carries no page id")
	}

	body := object(t, envelope.Results["body"])
	if text, _ := body["text"].(string); !strings.Contains(text, "2026 年春季课程") {
		t.Fatalf("the content step did not read the page: %+v", body)
	}

	nav := list(t, object(t, envelope.Results["nav"])["links"])
	if len(nav) != 3 {
		t.Fatalf("expected three links, got %d", len(nav))
	}
	first := object(t, nav[0])
	if ref, _ := first["ref"].(string); !strings.Contains(ref, "@1.l") {
		t.Fatalf("link references must carry the observation revision: %q", ref)
	}
	if url, _ := first["url"].(string); url != "https://example.com/course/algorithms" {
		t.Fatalf("relative link was not resolved: %q", url)
	}

	table := object(t, envelope.Results["rows"])
	if rows := list(t, table["rows"]); len(rows) != 3 {
		t.Fatalf("expected the three table rows, got %d", len(rows))
	}
	if taken := object(t, envelope.Results["busiest"]); len(list(t, taken["items"])) != 1 {
		t.Fatalf("data.take did not narrow the rows: %+v", taken)
	}

	if len(envelope.Artifacts) != 1 {
		t.Fatalf("the export did not report an artifact: %+v", envelope.Artifacts)
	}
	artifact := envelope.Artifacts[0]
	if artifact.Path != "exports/enroll.csv" || artifact.Format != "csv" || artifact.Bytes == 0 || len(artifact.SHA256) != 64 {
		t.Fatalf("artifact descriptor is incomplete: %+v", artifact)
	}
	written, err := os.ReadFile(filepath.Join(root, "exports", "enroll.csv"))
	if err != nil {
		t.Fatalf("the export is not on disk: %v", err)
	}
	records, err := csv.NewReader(strings.NewReader(string(written))).ReadAll()
	if err != nil {
		t.Fatalf("the export is not csv: %v", err)
	}
	if len(records) != 4 || !strings.Contains(string(written), "算法设计,4,120") {
		t.Fatalf("the export does not hold the table: %s", written)
	}

	// The model view has to be a single JSON document with the protocol tag, the
	// recorded state and the source list.
	view := mustOutput(t, envelope)
	if view["protocol"] != Protocol || view["status"] != StatusSucceeded || view["untrusted"] != true {
		t.Fatalf("the envelope header is wrong: %+v", view)
	}
	if results := object(t, view["results"]); results["home"] == nil {
		t.Fatal("results are keyed by alias")
	}
	if view["page_store"] == nil || view["budget"] == nil {
		t.Fatalf("the envelope must report the page budget: %+v", view)
	}
}

// A page handle and a reference are only as good as the observation they came from.
// Opening the same address again makes the old reference refuse to resolve, and the
// error says why instead of answering from different content.
func TestReferenceFromAnEarlierObservationIsRefused(t *testing.T) {
	env, _, _ := newEnv(t)
	first := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageOutline, From: "home", As: "shape"},
	}})
	if !first.OK {
		t.Fatalf("the first call failed: %+v", first.Failure)
	}
	tables := list(t, object(t, first.Results["shape"])["tables"])
	if len(tables) != 1 {
		t.Fatalf("expected one table summary, got %d", len(tables))
	}
	staleRef, _ := object(t, tables[0])["ref"].(string)
	if staleRef == "" {
		t.Fatal("the outline issued no table reference")
	}

	second := runRequest(t, env, Request{Steps: []Step{
		// The same address again: the store reuses the handle and bumps the revision.
		{Op: OpPageOpen, URL: homeURL, As: "fresh"},
		{Op: OpPageTable, From: "fresh", Ref: staleRef, As: "rows"},
	}})
	if second.OK || second.Status != StatusPartial {
		t.Fatalf("a stale reference must not answer: ok=%v status=%s", second.OK, second.Status)
	}
	if second.Failure == nil || second.Failure.Code != CodeStaleRef || second.Failure.Step != 2 {
		t.Fatalf("the failure must be STALE_REF at step 2: %+v", second.Failure)
	}
	if second.Next == "" {
		t.Fatal("a stale reference needs a next move")
	}
	// The step that did work is still reported: a failed plan is not rolled back.
	if _, kept := second.Results["fresh"]; !kept {
		t.Fatalf("the completed step was dropped: %+v", second.Results)
	}
}

// A plan is checked against itself before anything is fetched, so a mistake in the
// script costs no request and no wait.
func TestImpossiblePlansAreRefusedBeforeAnyFetch(t *testing.T) {
	cases := []struct {
		name  string
		steps []Step
		code  string
	}{
		{"unknown op", []Step{{Op: "page.execute_raw"}}, CodeUnknownOp},
		{"from a later step", []Step{{Op: OpPageContent, From: "home"}}, CodeInvalidStep},
		{"read a page from links", []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpPageLinks, From: "home", As: "nav"},
			{Op: OpPageContent, From: "nav"},
		}, CodeInvalidStep},
		{"follow without a target", []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpPageFollow, From: "home"},
		}, CodeInvalidStep},
		{"export without a name", []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpExport, From: "home"},
		}, CodeInvalidStep},
		{"duplicate alias", []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpPageOpen, URL: homeURL, As: "home"},
		}, CodeInvalidStep},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			env, source, _ := newEnv(t)
			envelope := runRequest(t, env, Request{Steps: testCase.steps})
			if envelope.OK || envelope.Failure == nil || envelope.Failure.Code != testCase.code {
				t.Fatalf("expected %s, got ok=%v failure=%+v", testCase.code, envelope.OK, envelope.Failure)
			}
			if source.fetchCount() != 0 {
				t.Fatalf("a refused plan must not fetch, got %d", source.fetchCount())
			}
			if envelope.Failure.Message == "" || envelope.Next == "" {
				t.Fatalf("a refusal needs a message and a next move: %+v", envelope.Failure)
			}
		})
	}
}

// The state is the caller's own JSON. It comes back with a digest so a continuation
// can tell whether it is looking at what it sent, and it is bounded so it cannot be
// used to smuggle a page through the transcript.
func TestStateCrossesCallsAndIsBounded(t *testing.T) {
	env, _, _ := newEnv(t)
	counter := json.Number("3")
	first := runRequest(t, env, Request{
		State: map[string]any{"cursor": counter},
		Steps: []Step{
			{Op: OpStateSet, Key: "page", Value: "p-test@1"},
		},
	})
	if !first.OK {
		t.Fatalf("the call failed: %+v", first.Failure)
	}
	if first.StateSHA256 == "" || len(first.State) != 2 {
		t.Fatalf("state was not echoed: %+v %q", first.State, first.StateSHA256)
	}
	again := runRequest(t, env, Request{State: first.State, Steps: []Step{{Op: OpWebInfo}}})
	if again.StateSHA256 != first.StateSHA256 {
		t.Fatalf("the same state must produce the same digest: %q vs %q", again.StateSHA256, first.StateSHA256)
	}

	big := strings.Repeat("x", 9<<10)
	tooBig := runRequest(t, env, Request{
		State: map[string]any{"blob": big},
		Steps: []Step{{Op: OpWebInfo}},
	})
	if tooBig.OK || tooBig.Failure == nil || tooBig.Failure.Code != CodeStateInvalid {
		t.Fatalf("an oversized state must be refused before the plan: %+v", tooBig.Failure)
	}
}

// The export destination is the only place a plan writes, and it follows the same rule
// the workspace tools follow: a different file is never replaced by accident.
func TestExportIsConfinedAndNeverClobbersSilently(t *testing.T) {
	env, _, root := newEnv(t)
	if err := os.MkdirAll(filepath.Join(root, "exports"), 0o700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(root, "exports", "report.md")
	if err := os.WriteFile(existing, []byte("a person wrote this\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpExport, From: "home", Name: "exports/report.md", Format: "md"},
	}
	blocked := runRequest(t, env, Request{Steps: base})
	if blocked.OK || blocked.Failure == nil || blocked.Failure.Code != CodeExportExists {
		t.Fatalf("a different file must not be replaced: ok=%v failure=%+v", blocked.OK, blocked.Failure)
	}
	if saved, err := os.ReadFile(existing); err != nil || string(saved) != "a person wrote this\n" {
		t.Fatalf("the existing file changed: %q %v", saved, err)
	}

	// Re-running the same export is idempotent: identical bytes are not a clobber.
	first := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpExport, From: "home", Name: "exports/page.md", Format: "md"},
	}})
	if !first.OK || len(first.Artifacts) != 1 {
		t.Fatalf("the first export failed: %+v", first.Failure)
	}
	repeated := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpExport, From: "home", Name: "exports/page.md", Format: "md"},
	}})
	if !repeated.OK {
		t.Fatalf("re-exporting identical bytes must be allowed: %+v", repeated.Failure)
	}

	for _, name := range []string{"../outside.md", "/etc/passwd", ".hidden.md", "a/../../b.md"} {
		env, _, _ := newEnv(t)
		envelope := runRequest(t, env, Request{Steps: []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpExport, From: "home", Name: name, Format: "md"},
		}})
		if envelope.OK {
			t.Fatalf("export %q escaped the workspace", name)
		}
		if envelope.Failure == nil || envelope.Failure.Stage != StageWorkspace {
			t.Fatalf("export %q failed for the wrong reason: %+v", name, envelope.Failure)
		}
	}
}

// A locator that matches several things returns the candidates. Picking the first one
// is how a wrong link gets followed, so it is refused rather than guessed.
func TestLocatorReturnsCandidatesInsteadOfGuessing(t *testing.T) {
	env, _, _ := newEnv(t)
	narrowed := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpLocator, From: "home", Filter: "算法", As: "pick"},
	}})
	if !narrowed.OK {
		t.Fatalf("the locator failed: %+v", narrowed.Failure)
	}
	pick := object(t, narrowed.Results["pick"])
	if asInt(t, pick["count"]) != 1 || pick["ambiguous"] != false || pick["selected"] == nil {
		t.Fatalf("one match is not ambiguous and is selected: %+v", pick)
	}

	multiple := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpLocator, From: "home", Limit: 5, As: "pick"},
	}})
	pickMultiple := object(t, multiple.Results["pick"])
	if pickMultiple["ambiguous"] != true || pickMultiple["selected"] != nil {
		t.Fatalf("several matches must come back as candidates: %+v", pickMultiple)
	}
	if len(list(t, pickMultiple["candidates"])) != 3 {
		t.Fatalf("expected three candidates: %+v", pickMultiple)
	}

	// A reference selects exactly one, and a page restored by page.use keeps the
	// revision the reference was taken from, so a reference crosses calls while the
	// address is not fetched again.
	nav := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageLinks, From: "home", As: "nav"},
	}})
	home := object(t, nav.Results["home"])
	links := list(t, object(t, nav.Results["nav"])["links"])
	picked := object(t, links[1])["ref"].(string)
	selected := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: home["page_id"].(string), Revision: asInt(t, home["revision"]), As: "home"},
		{Op: OpLocator, From: "home", Ref: picked, As: "chosen"},
	}})
	if !selected.OK {
		t.Fatalf("restoring the page and locating its link failed: %+v", selected.Failure)
	}
	chosen := object(t, selected.Results["chosen"])
	if chosen["ambiguous"] != false || chosen["selected"] == nil {
		t.Fatalf("a ref must select one candidate: %+v", chosen)
	}
	if text := object(t, chosen["selected"])["text"]; text != "编译原理" {
		t.Fatalf("selected the wrong link: %v", text)
	}
}

// Paging must not lose a character at a boundary, in either direction.
func TestContentPagingNeverSplitsCharacters(t *testing.T) {
	env, _, _ := newEnv(t)
	opened := runRequest(t, env, Request{Steps: []Step{{Op: OpPageOpen, URL: homeURL, As: "home"}}})
	if !opened.OK {
		t.Fatalf("open failed: %+v", opened.Failure)
	}
	full := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageContent, From: "home", Limit: 6000, As: "all"},
	}})
	whole := object(t, full.Results["all"])["text"].(string)
	if len(whole) < 80 {
		t.Fatalf("fixture content is too short to page: %q", whole)
	}

	var assembled strings.Builder
	offset := 0
	for page := 0; page < 200; page++ {
		envelope := runRequest(t, env, Request{Steps: []Step{
			{Op: OpPageOpen, URL: homeURL, As: "home"},
			{Op: OpPageContent, From: "home", Offset: offset, Limit: 7, As: "part"},
		}})
		if !envelope.OK {
			t.Fatalf("page at %d failed: %+v", offset, envelope.Failure)
		}
		part := object(t, envelope.Results["part"])
		assembled.WriteString(part["text"].(string))
		if part["eof"] == true {
			break
		}
		offset = asInt(t, part["next_offset"])
	}
	if assembled.String() != whole {
		t.Fatalf("paged reads do not reassemble:\n%q\n%q", assembled.String(), whole)
	}
}

// A network failure keeps its stage, code and retryability: the caller branches on the
// code, not on prose, and the same codes are what a future browser backend must return.
func TestWebFailureKeepsItsStructure(t *testing.T) {
	env, source, _ := newEnv(t)
	source.failures["https://example.com/private"] = &webtools.Failure{
		Stage: webtools.StagePolicy, Code: webtools.CodePrivateDestination,
		Message: "the destination is a private address", Host: "example.com",
	}
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: "https://example.com/private", As: "secret"},
	}})
	if envelope.OK {
		t.Fatal("a refused destination must not look like a page")
	}
	bad := envelope.Failure
	if bad == nil || bad.Stage != webtools.StagePolicy || bad.Code != webtools.CodePrivateDestination || bad.Host != "example.com" {
		t.Fatalf("the failure lost its structure: %+v", bad)
	}
	if envelope.Status != StatusFailed || envelope.Next == "" {
		t.Fatalf("a refused destination needs a status and a next move: %+v", envelope)
	}
	if _, kept := envelope.Results["secret"]; kept {
		t.Fatal("a refused step must not produce a result")
	}
}

// The browser target is the reserved seam. Selecting it fails closed, so no caller can
// believe a page was rendered when this host has no renderer.
func TestBrowserTargetFailsClosed(t *testing.T) {
	env, source, _ := newEnv(t)
	envelope := runRequest(t, env, Request{Target: TargetBrowser, Steps: []Step{{Op: OpPageOpen, URL: homeURL}}})
	if envelope.OK || envelope.Failure == nil || envelope.Failure.Code != CodeBrowserUnavailable {
		t.Fatalf("browser target must fail closed: ok=%v failure=%+v", envelope.OK, envelope.Failure)
	}
	if envelope.Failure.Stage != StageBackend {
		t.Fatalf("the seam reports a missing backend: %+v", envelope.Failure)
	}
	if source.fetchCount() != 0 {
		t.Fatal("the browser target must not fall back to a static fetch")
	}
	info := runRequest(t, env, Request{Steps: []Step{{Op: OpWebInfo}}})
	backends := list(t, object(t, info.Results["step1"])["backends"])
	for _, item := range backends {
		backend := object(t, item)
		if backend["name"] == "dynamic-browser" && backend["available"] != false {
			t.Fatalf("the info step must not claim a browser: %+v", backend)
		}
	}
}

// Help is fetched, not resident: the whole SDK comes back only when it is asked for.
func TestHelpIsOnDemand(t *testing.T) {
	env, _, _ := newEnv(t)
	help := runRequest(t, env, Request{Action: ActionHelp, Topic: "ops"})
	if !help.OK || help.Help == nil || len(help.Help.Ops) != len(OpNames) {
		t.Fatalf("help did not describe the ops: %+v", help.Help)
	}
	if !strings.Contains(help.Help.Text, "artifacts.export") {
		t.Fatalf("the ops topic must name the export step: %q", help.Help.Text)
	}
	unknown := runRequest(t, env, Request{Action: ActionHelp, Topic: "screenshot"})
	if unknown.OK || unknown.Failure == nil || unknown.Failure.Code != CodeInvalidRequest {
		t.Fatalf("an unknown topic must be refused: %+v", unknown.Failure)
	}
	overview := runRequest(t, env, Request{Action: ActionHelp})
	if !overview.OK || len(overview.Help.Examples) == 0 {
		t.Fatalf("the overview must carry worked examples: %+v", overview.Help)
	}
}

// The output bound drops whole results instead of cutting JSON, so what the model gets
// is still a document it can read.
func TestOversizedOutputDropsWholeResults(t *testing.T) {
	env := Envelope{
		Protocol: Protocol, Action: ActionRun, Status: StatusSucceeded, OK: true,
		Results: map[string]any{
			"small": map[string]any{"text": "ok"},
			"huge":  map[string]any{"text": strings.Repeat("x", 4000)},
			"also":  map[string]any{"text": strings.Repeat("y", 4000)},
		},
		ResultOrder: []string{"small", "huge", "also"},
	}
	output, err := env.Output(2000)
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(output), &view); err != nil {
		t.Fatalf("the trimmed view is not JSON: %v", err)
	}
	omitted := list(t, view["omitted_results"])
	if len(omitted) == 0 {
		t.Fatalf("nothing was reported as omitted: %+v", view)
	}
	if view["results"] == nil {
		t.Skip("the whole result set had to be dropped, which the fallback allows")
	}
}

// A plan reaching the workspace reads and lists the approved tree, and gets the digest
// that a later export needs.
func TestWorkspaceReadAndListAreConfined(t *testing.T) {
	env, _, root := newEnv(t)
	if err := os.MkdirAll(filepath.Join(root, "exports"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "exports", "rows.csv"), []byte("a,b\n1,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpWorkspaceRead, Path: "exports/rows.csv", As: "file"},
		{Op: OpWorkspaceList, Path: "exports", As: "dir"},
	}})
	if !envelope.OK {
		t.Fatalf("workspace steps failed: %+v", envelope.Failure)
	}
	file := object(t, envelope.Results["file"])
	if text, _ := file["text"].(string); !strings.Contains(text, "a,b") {
		t.Fatalf("the file was not read: %+v", file)
	}
	if digest, _ := file["sha256"].(string); len(digest) != 64 {
		t.Fatalf("a read must publish the digest an export needs: %+v", file)
	}
	dir := object(t, envelope.Results["dir"])
	if len(list(t, dir["entries"])) != 1 {
		t.Fatalf("the listing is wrong: %+v", dir)
	}

	for _, path := range []string{"../secret", "/etc/passwd", "exports/.hidden"} {
		env, _, _ := newEnv(t)
		refused := runRequest(t, env, Request{Steps: []Step{{Op: OpWorkspaceRead, Path: path}}})
		if refused.OK || refused.Failure == nil || refused.Failure.Stage != StageWorkspace {
			t.Fatalf("workspace read %q was not refused: %+v", path, refused.Failure)
		}
	}
}

// A step that fails inside a plan stops it and reports what already happened. The
// caller keeps the pages it opened, because the store is not the plan's.
func TestFailedStepKeepsWhatAlreadyWorked(t *testing.T) {
	env, source, _ := newEnv(t)
	source.pages["https://example.com/broken"] = ""
	source.failures["https://example.com/broken"] = &webtools.Failure{Stage: webtools.StageStatus, Code: webtools.CodeServerError, Message: "the site reported its own failure", Retryable: true, Status: 500}
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageOpen, URL: "https://example.com/broken", As: "broken"},
		{Op: OpPageLinks, From: "home", As: "nav"},
	}})
	if envelope.Status != StatusPartial || envelope.Failure == nil || envelope.Failure.Code != webtools.CodeServerError {
		t.Fatalf("expected a partial failure with the server code: %+v", envelope.Failure)
	}
	if _, kept := envelope.Results["home"]; !kept {
		t.Fatalf("the page that did open was dropped: %+v", envelope.Results)
	}
	if _, attempted := envelope.Results["nav"]; attempted {
		t.Fatal("a plan must not run past a failed step unless asked to")
	}
	// The handle from the successful step is still usable in a later call.
	home := object(t, envelope.Results["home"])
	reused := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: home["page_id"].(string), Revision: asInt(t, home["revision"]), As: "again"},
	}})
	if !reused.OK {
		t.Fatalf("the page handle did not survive the failed call: %+v", reused.Failure)
	}
}

// Following a link is how a plan walks a directory: the step takes a reference the
// page actually issued, opens that address through the same egress path, and returns
// the new page as a handle with its own revision.
func TestFollowTakesAnObservedReference(t *testing.T) {
	env, source, _ := newEnv(t)
	source.mu.Lock()
	source.pages["https://example.com/course/algorithms"] = `<html><head><title>算法设计</title></head><body><h1>算法设计</h1><p>本课程介绍算法分析。</p></body></html>`
	source.mu.Unlock()

	first := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageLinks, From: "home", As: "nav"},
	}})
	if !first.OK {
		t.Fatalf("the first call failed: %+v", first.Failure)
	}
	links := list(t, object(t, first.Results["nav"])["links"])
	ref := object(t, links[0])["ref"].(string)
	home := object(t, first.Results["home"])

	second := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: home["page_id"].(string), Revision: asInt(t, home["revision"]), As: "home"},
		{Op: OpPageFollow, From: "home", Ref: ref, As: "detail"},
	}})
	if !second.OK {
		t.Fatalf("following an observed link failed: %+v", second.Failure)
	}
	detail := object(t, second.Results["detail"])
	if detail["url"] != "https://example.com/course/algorithms" || detail["title"] != "算法设计" {
		t.Fatalf("the followed page is wrong: %+v", detail)
	}
	if detail["page_id"] == home["page_id"] {
		t.Fatal("a followed page needs its own handle")
	}
	if source.fetchCount() != 2 {
		t.Fatalf("one open plus one follow is two fetches, got %d", source.fetchCount())
	}
	if _, recorded := second.Results["step2"]; recorded {
		t.Fatal("a step without an alias is recorded under its position, not twice")
	}

	// A link this host cannot open is a structured failure, not an empty page.
	missing := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: home["page_id"].(string), Revision: asInt(t, home["revision"]), As: "home"},
		{Op: OpPageFollow, From: "home", Ref: object(t, links[2])["ref"].(string), As: "detail"},
	}})
	if missing.OK || missing.Failure == nil || missing.Failure.Code != webtools.CodeNotFound {
		t.Fatalf("a link with no fixture must fail with the shared code: %+v", missing.Failure)
	}
}

// A step field that does not exist is a mistake, not an extra property to ignore.
// Without this the model would write "target" instead of "url" and the step would run
// with an empty address.
func TestUnknownStepFieldsAreRefused(t *testing.T) {
	raw := json.RawMessage(`{"action":"run","steps":[{"op":"page.open","target":"https://example.com/","as":"home"}]}`)
	if _, err := ParseRequest(raw); err == nil {
		t.Fatal("an unknown step field must be refused instead of ignored")
	}
	raw = json.RawMessage(`{"action":"run","steps":[{"op":"page.open","url":"https://example.com/","as":"home"}],"unknown":true}`)
	if _, err := ParseRequest(raw); err == nil {
		t.Fatal("an unknown top-level field must be refused")
	}
	raw = json.RawMessage(`{"action":"run","steps":[{"op":"page.open","url":"https://example.com/","as":"home"}]}`)
	if _, err := ParseRequest(raw); err != nil {
		t.Fatalf("a valid plan was refused: %v", err)
	}
	raw = json.RawMessage(`{"action":"run","steps":[]}`)
	if _, err := ParseRequest(raw); err != nil {
		// An empty plan is a plan-level refusal, not a decode error.
		t.Fatalf("decoding must not reject an empty plan: %v", err)
	}
	env, _, _ := newEnv(t)
	empty := runRequest(t, env, Request{Steps: []Step{}})
	if empty.OK || empty.Failure == nil || empty.Failure.Code != CodeInvalidRequest {
		t.Fatalf("an empty plan must be refused: %+v", empty.Failure)
	}
}

// Locating a passage and reshaping what was found are the two steps that replace
// extra model turns: the host does the string work over data it already holds.
func TestFindAndProjectWorkOverOneObservation(t *testing.T) {
	env, source, _ := newEnv(t)
	source.results = []webtools.Result{
		{Title: "课程目录 2026", URL: homeURL, Snippet: "春季课程"},
	}
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageFind, From: "home", Query: "教务办公室", As: "hit"},
		{Op: OpWebSearch, Query: "课程目录", As: "hits"},
		{Op: OpDataProject, From: "hits", Fields: []string{"title", "url"}, As: "picked"},
	}})
	if !envelope.OK {
		t.Fatalf("find and project failed: %+v", envelope.Failure)
	}
	found := object(t, envelope.Results["hit"])
	if asInt(t, found["hit_count"]) != 1 {
		t.Fatalf("expected one passage, got %+v", found)
	}
	match := object(t, list(t, found["matches"])[0])
	if offset := asInt(t, match["offset"]); offset <= 0 {
		t.Fatalf("a match needs a byte offset to read from: %+v", match)
	}
	if text, _ := match["text"].(string); !strings.Contains(text, "教务办公室") {
		t.Fatalf("the passage does not contain the phrase: %q", text)
	}

	// A phrase that is not there is an empty result with an explanation, not an error.
	absent := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageFind, From: "home", Query: "不存在的句子", As: "hit"},
	}})
	if !absent.OK {
		t.Fatalf("a missing phrase must not fail the plan: %+v", absent.Failure)
	}
	if asInt(t, object(t, absent.Results["hit"])["hit_count"]) != 0 {
		t.Fatalf("expected no hits: %+v", absent.Results["hit"])
	}

	picked := list(t, object(t, envelope.Results["picked"])["items"])
	if len(picked) != 1 {
		t.Fatalf("data.project lost the item: %+v", picked)
	}
	projected := object(t, picked[0])
	if projected["title"] != "课程目录 2026" || projected["snippet"] != nil {
		t.Fatalf("data.project kept the wrong keys: %+v", projected)
	}
}
