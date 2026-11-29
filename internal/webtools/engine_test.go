package webtools

import (
	"net/url"
	"strings"
	"testing"
)

func documentBase(t *testing.T, value string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// The old reader matched one literal class attribute with a fixed regular
// expression. A DOM read must survive the same markup written differently —
// single quotes, another attribute first, upper case tags — because the engine is
// free to change any of that without changing what the page means.
func TestBingAdapterReadsEquivalentMarkup(t *testing.T) {
	base := documentBase(t, "https://www.bing.com/search")
	page := `<OL>
<li data-id="9" class='b_algo'><H2><a href='https://example.org/first'>第一条 <b>结果</b></a></H2><p>第一段摘要</p></li>
<LI CLASS="b_algo extra"><h2><a href="https://example.org/second">第二条</a></h2><div><p>第二段摘要</p></div></LI>
</OL>`
	parsed, err := bingEngine{}.Parse(base, page)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Quality != ParseExact || parsed.Containers != 2 || len(parsed.Results) != 2 {
		t.Fatalf("unexpected read: %+v", parsed)
	}
	if parsed.Results[0].Title != "第一条 结果" || parsed.Results[0].Snippet != "第一段摘要" {
		t.Fatalf("first candidate wrong: %+v", parsed.Results[0])
	}
	if parsed.Results[1].URL != "https://example.org/second" {
		t.Fatalf("second candidate wrong: %+v", parsed.Results[1])
	}
}

// A second engine is a second adapter, not a second code path through the client.
func TestDuckDuckGoAdapterUnwrapsItsWrapperAndSkipsAds(t *testing.T) {
	base := documentBase(t, "https://html.duckduckgo.com/html/")
	page := `<div class="result results_links">
  <h2 class="result__title"><a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fexample.org%2Freal&amp;rut=abc">真正的结果</a></h2>
  <a class="result__snippet" href="#">真正的摘要</a>
</div>
<div class="result result--ad">
  <h2 class="result__title"><a class="result__a" href="https://ads.example/">广告</a></h2>
</div>`
	parsed, err := duckDuckGoEngine{}.Parse(base, page)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Results) != 1 {
		t.Fatalf("want the organic result only, got %+v", parsed.Results)
	}
	if parsed.Results[0].URL != "https://example.org/real" {
		t.Fatalf("wrapper not unwrapped: %q", parsed.Results[0].URL)
	}
	if parsed.Results[0].Snippet != "真正的摘要" {
		t.Fatalf("snippet wrong: %q", parsed.Results[0].Snippet)
	}
}

// The fallback exists so a newly configured source works without a code change, but
// it must be honest about being structural inference and must not dress up an article
// page as a result list.
func TestStructuralAdapterNeedsAResultList(t *testing.T) {
	base := documentBase(t, "https://search.unknown.example/")
	var results strings.Builder
	results.WriteString(`<html><body><nav><h2><a href="https://nav.example/">导航</a></h2></nav>`)
	for i := 0; i < 4; i++ {
		results.WriteString(`<div class="item"><h3><a href="https://site.example/page` + string(rune('a'+i)) + `">候选 ` + string(rune('a'+i)) + `</a></h3><p>说明 ` + string(rune('a'+i)) + `</p></div>`)
	}
	results.WriteString(`<footer><h2><a href="https://footer.example/">页脚</a></h2></footer></body></html>`)
	parsed, err := htmlEngine{}.Parse(base, results.String())
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Quality != ParseHeuristic || len(parsed.Results) != 4 {
		t.Fatalf("structural read failed: %+v", parsed)
	}
	for _, result := range parsed.Results {
		if strings.Contains(result.URL, "nav.example") || strings.Contains(result.URL, "footer.example") {
			t.Fatalf("page chrome leaked into candidates: %+v", result)
		}
	}
	if parsed.Results[0].Snippet != "说明 a" {
		t.Fatalf("snippet not read from the same block: %q", parsed.Results[0].Snippet)
	}

	article := `<html><body><h2><a href="https://site.example/only">唯一的标题</a></h2><p>正文</p></body></html>`
	thin, err := htmlEngine{}.Parse(base, article)
	if err != nil {
		t.Fatal(err)
	}
	if len(thin.Results) != 0 {
		t.Fatalf("a single heading link is not a result list: %+v", thin.Results)
	}
}

// Endpoints are often a mirror in front of an engine, so the parsing chain is chosen
// from the body rather than only from the host name.
func TestAdapterChainReadsKnownMarkupOnAnUnknownHost(t *testing.T) {
	endpoint := documentBase(t, "https://mirror.example/search")
	page := `<li class="b_algo"><h2><a href="https://example.org/a">结果</a></h2><p>摘要</p></li>`
	for _, adapter := range adaptersFor(endpoint) {
		parsed, err := adapter.Parse(endpoint, page)
		if err != nil {
			t.Fatalf("%s: %v", adapter.Name(), err)
		}
		if len(parsed.Results) == 1 {
			if adapter.Name() != "bing" {
				t.Fatalf("the adapter that reads this markup should be named in the report, got %q", adapter.Name())
			}
			return
		}
	}
	t.Fatal("no adapter in the chain could read known markup")
}

// The engine's own options are recorded, and the user's query is never one of them:
// qualifiers stay in q.
func TestEngineRequestsRecordVariantsWithoutTouchingTheQuery(t *testing.T) {
	latin := bingEngine{}.Requests("landlock")
	if len(latin) != 2 {
		t.Fatalf("a latin query should have a fallback variant: %+v", latin)
	}
	if latin[0].Params.Get("ensearch") != "1" || latin[1].Params.Get("ensearch") != "" {
		t.Fatalf("variants are wrong: %+v", latin)
	}
	for _, variant := range latin {
		if variant.Params.Get("q") != "" {
			t.Fatal("the query must not travel as an engine option")
		}
		if variant.Note == "" {
			t.Fatal("a variant without a reason cannot be explained in the report")
		}
	}
	cjk := bingEngine{}.Requests("大肥鱼")
	if len(cjk) != 1 || len(cjk[0].Params) != 0 {
		t.Fatalf("a CJK query has no english-index variant: %+v", cjk)
	}
}
