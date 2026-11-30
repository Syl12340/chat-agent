package webtools

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// searchFake serves one canned body per request and records what was asked.
type searchFake struct {
	requests []string
	respond  func(query string) (*http.Response, error)
}

func (f *searchFake) transport() roundTripFunc {
	return func(req *http.Request) (*http.Response, error) {
		query := req.URL.Query().Get("q")
		f.requests = append(f.requests, query)
		if f.respond != nil {
			return f.respond(query)
		}
		return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/x">` + query + `</a></h2><p>片段</p></li>`), nil
	}
}

func htmlResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func searchClient(t *testing.T, fake *searchFake) *Client {
	t.Helper()
	client, err := New(Config{Enabled: true, SearchURL: "https://search.example/search"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	client.http.Transport = fake.transport()
	return client
}

// The report must be able to say what the person asked for, what reached the engine,
// and which of the user's constraints survived. A search that quietly rewrites the
// question is answering something else.
func TestReportKeepsTheOriginalQueryAndQualifiers(t *testing.T) {
	fake := &searchFake{}
	client := searchClient(t, fake)
	report, results, err := client.SearchDetailed(context.Background(), `  大 肥 鱼 site:zhihu.com -广告  `)
	if err != nil {
		t.Fatal(err)
	}
	if report.Query.Original != "大 肥 鱼 site:zhihu.com -广告" {
		t.Fatalf("original query lost: %q", report.Query.Original)
	}
	if report.Query.Effective != "大肥鱼 site:zhihu.com -广告" {
		t.Fatalf("effective query = %q", report.Query.Effective)
	}
	if len(report.Query.Rewrites) == 0 {
		t.Fatal("a rewrite must be recorded, not silent")
	}
	joined := strings.Join(report.Query.Qualifiers, " ")
	if !strings.Contains(joined, "site:zhihu.com") || !strings.Contains(joined, "-广告") {
		t.Fatalf("qualifiers were not recorded: %v", report.Query.Qualifiers)
	}
	if fake.requests[0] != "大肥鱼 site:zhihu.com -广告" {
		t.Fatalf("engine received %q, so the constraints were not preserved", fake.requests[0])
	}
	if len(results) != 1 {
		t.Fatalf("unexpected results: %+v", results)
	}
}

// Unconstrained queries may be simplified, with the change recorded.
func TestDegradedRetryIsRecorded(t *testing.T) {
	fake := &searchFake{respond: func(query string) (*http.Response, error) {
		if query == "大肥鱼" {
			return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/fish">为什么叫大肥鱼</a></h2><p>大肥鱼的说法</p></li>`), nil
		}
		return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/dict">大（汉语文字）</a></h2><p>字典页</p></li>`), nil
	}}
	client := searchClient(t, fake)
	report, results, err := client.SearchDetailed(context.Background(), `大肥鱼 昵称 出处`)
	if err != nil {
		t.Fatal(err)
	}
	if report.Downgrade == nil || report.Downgrade.From != `大肥鱼 昵称 出处` || report.Downgrade.To != "大肥鱼" {
		t.Fatalf("downgrade not recorded: %+v", report.Downgrade)
	}
	if len(report.Attempts) != 2 || report.Attempts[0].Query == report.Attempts[1].Query {
		t.Fatalf("both attempts must be visible: %+v", report.Attempts)
	}
	if report.Query.Effective != "大肥鱼" {
		t.Fatalf("effective query should name the query that produced the results: %q", report.Query.Effective)
	}
	if len(results) != 1 || !strings.Contains(results[0].Title, "大肥鱼") {
		t.Fatalf("degraded results wrong: %+v", results)
	}
}

// Six outcomes used to share one "fetch failed". Each one calls for a different next
// step, so each one is asserted here.
func TestEmptyAndFailedSearchesAreToldApart(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"honest empty answer", `<html><body><p>There are no results for qwerty.</p></body></html>`, CodeNoResults},
		{"verification wall", `<html><body><h1>请完成安全验证</h1><p>请拖动滑块</p></body></html>`, CodeChallengeRequired},
		{"markup changed inside blocks", `<li class="b_algo"><div class="title-only">no heading and no anchor</div></li>`, CodeSearchParseFailed},
		{"markup changed entirely", `<html><body><div id="app"></div></body></html>`, CodeSearchParseFailed},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fake := &searchFake{respond: func(string) (*http.Response, error) { return htmlResponse(test.body), nil }}
			client := searchClient(t, fake)
			report, results, err := client.SearchDetailed(context.Background(), "qwerty")
			if err != nil {
				t.Fatalf("an operational failure is reported, not returned: %v", err)
			}
			if len(results) != 0 || report.Outcome != test.want {
				t.Fatalf("outcome = %q results = %d, want %q", report.Outcome, len(results), test.want)
			}
			if report.Failure == nil || report.Failure.Code != test.want || report.Failure.Suggestion == "" {
				t.Fatalf("failure must be classified with a next step: %+v", report.Failure)
			}
		})
	}
}

// A challenge is judged on visible words. Search engines ship "captcha" inside their
// own scripts on ordinary results pages; matching the source instead of the page
// turned a working search into "a human must intervene".
func TestCaptchaInAScriptIsNotAChallenge(t *testing.T) {
	body := `<script>window.captchaConfig={enabled:false};</script>
<li class="b_algo"><h2><a href="https://example.org/a">正常结果</a></h2><p>摘要</p></li>`
	fake := &searchFake{respond: func(string) (*http.Response, error) { return htmlResponse(body), nil }}
	client := searchClient(t, fake)
	report, results, err := client.SearchDetailed(context.Background(), "正常结果")
	if err != nil {
		t.Fatal(err)
	}
	if report.Outcome != "OK" || len(results) != 1 {
		t.Fatalf("script text was mistaken for a wall: %+v", report)
	}
}

func TestRateLimitCarriesItsWaitInstruction(t *testing.T) {
	fake := &searchFake{respond: func(string) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"12"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}}
	client := searchClient(t, fake)
	report, _, err := client.SearchDetailed(context.Background(), "throttled")
	if err != nil {
		t.Fatal(err)
	}
	if report.Outcome != CodeRateLimited {
		t.Fatalf("outcome = %q", report.Outcome)
	}
	if report.Failure.RetryAfter != 12 || !report.Failure.Retryable {
		t.Fatalf("the server's instruction was lost: %+v", report.Failure)
	}
	if len(report.Attempts) != 1 {
		t.Fatalf("a rate limit must not be retried: %+v", report.Attempts)
	}
}

func TestUnresolvableHostIsANetworkClassification(t *testing.T) {
	client, err := New(Config{Enabled: true, AllowedHosts: []string{"missing.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.resolver = resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "missing.example"}
	})
	_, err = client.Fetch(context.Background(), "https://missing.example/")
	failure := FailureOf(err)
	if failure == nil || failure.Code != CodeDNSFailed || failure.Suggestion == "" {
		t.Fatalf("DNS failure not classified: %+v", failure)
	}
}

// A second configured source is the bounded fallback: one source that cannot be read
// must not end the search, and the report has to show both attempts.
func TestSecondSourceIsTriedWhenTheFirstCannotBeRead(t *testing.T) {
	client, err := New(Config{Enabled: true, SearchURL: "https://first.example/search https://second.example/search"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Hostname() == "first.example" {
			return htmlResponse(`<html><body><div id="app"></div></body></html>`), nil
		}
		return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/found">landlock 来自第二来源</a></h2><p>摘要 landlock</p></li>`), nil
	})
	report, results, err := client.SearchDetailed(context.Background(), "landlock")
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || report.Outcome != "OK" {
		t.Fatalf("fallback did not return the second source's results: %+v", report)
	}
	if len(report.Attempts) != 2 || report.Attempts[0].Source != "first.example" || report.Attempts[1].Source != "second.example" {
		t.Fatalf("attempts must show the fallback: %+v", report.Attempts)
	}
	if report.Attempts[0].Outcome != CodeSearchParseFailed {
		t.Fatalf("the first source's failure was lost: %+v", report.Attempts[0])
	}
}

// Hammering a wall is exactly what the design forbids, so a challenge ends the walk
// instead of moving on. Novel sources would only get the same treatment.
func TestChallengeStopsTheWalk(t *testing.T) {
	client, err := New(Config{Enabled: true, SearchURL: "https://first.example/search,https://second.example/search"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	reached := []string{}
	client.http.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		reached = append(reached, req.URL.Hostname())
		return htmlResponse(`<html><body><p>Verify you are human to continue.</p></body></html>`), nil
	})
	report, _, err := client.SearchDetailed(context.Background(), "blocked")
	if err != nil {
		t.Fatal(err)
	}
	if report.Outcome != CodeChallengeRequired {
		t.Fatalf("outcome = %q", report.Outcome)
	}
	if len(reached) != 1 {
		t.Fatalf("a verification wall must not be retried on another source: %v", reached)
	}
}

// A list whose entries mention nothing from the query is not an answer, and the code
// says so while still returning what was found.
func TestLowRelevanceIsACodeNotAnAnswer(t *testing.T) {
	fake := &searchFake{respond: func(string) (*http.Response, error) {
		return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/momo">陌陌直播教程</a></h2><p>与查询无关</p></li>`), nil
	}}
	client := searchClient(t, fake)
	report, results, err := client.SearchDetailed(context.Background(), "landlock")
	if err != nil {
		t.Fatal(err)
	}
	if report.Outcome != CodeLowRelevance || report.Failure == nil || report.Failure.Code != CodeLowRelevance {
		t.Fatalf("outcome = %q failure = %+v", report.Outcome, report.Failure)
	}
	if len(results) != 1 {
		t.Fatalf("the candidates are still returned for inspection: %+v", results)
	}
	if report.Relevance.Total != len(results) {
		t.Fatalf("relevance must describe the list the caller sees: %+v", report.Relevance)
	}
	// The compatibility call keeps the old contract: candidates without an error.
	if results, err := client.Search(context.Background(), "landlock"); err != nil || len(results) != 1 {
		t.Fatalf("Search() = %d results, %v", len(results), err)
	}
}

func TestSearchCompatReturnsAnErrorForAHardFailure(t *testing.T) {
	fake := &searchFake{respond: func(string) (*http.Response, error) {
		return htmlResponse(`<html><body><h1>没有与此相关的结果</h1></body></html>`), nil
	}}
	client := searchClient(t, fake)
	results, err := client.Search(context.Background(), "nothing")
	if err == nil || results != nil {
		t.Fatalf("a hard failure must stay an error for old callers: %v", err)
	}
	if FailureOf(err).Code != CodeNoResults {
		t.Fatalf("wrong code: %v", err)
	}
}

func TestDegradedRetryPreservesExplicitConstraints(t *testing.T) {
	for _, query := range []string{`大肥鱼 site:example.org`, `大肥鱼 filetype:pdf`, `大肥鱼 -广告`, `"大肥鱼" 昵称 出处`} {
		t.Run(query, func(t *testing.T) {
			fake := &searchFake{respond: func(string) (*http.Response, error) {
				return htmlResponse(`<li class="b_algo"><h2><a href="https://example.org/dict">大（汉语文字）</a></h2><p>字典页</p></li>`), nil
			}}
			report, _, err := searchClient(t, fake).SearchDetailed(context.Background(), query)
			if err != nil {
				t.Fatal(err)
			}
			if report.Downgrade != nil || report.Query.Effective != query {
				t.Fatalf("constraints changed: %+v", report)
			}
			for _, sent := range fake.requests {
				if sent != query {
					t.Fatalf("unconstrained request: %q", sent)
				}
			}
		})
	}
}
