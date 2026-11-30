package webtools

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// A browser-like UA is required because search engines reject unknown clients
// while still serving the same public results page to any visitor.
const browserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// maxCandidates is how many results reach the model. The engine page carries more;
// the rest is noise for a model that has to read all of it.
const maxCandidates = 5

// Result is one candidate from an engine's results page.
//
// Snippet is the engine's own summary of the page — never text this tool observed on
// it. The distinction is carried all the way to the tool result, because a snippet
// quoted as if it had been read is the most common way a citation becomes a lie.
type Result struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// QueryTrace records what the caller asked for and what actually reached the engine.
// A search that quietly turns "大肥鱼 昵称 出处 含义" into "大肥鱼" answers a different
// question; the model has to be able to see that it did.
type QueryTrace struct {
	// Original is the query exactly as the caller passed it.
	Original string `json:"original"`
	// Effective is the query whose results are being returned.
	Effective string `json:"effective"`
	// Rewrites lists mechanical edits with the reason for each.
	Rewrites []string `json:"rewrites,omitempty"`
	// Qualifiers are the user's constraints that were kept verbatim (quoted phrases,
	// site:, filetype:, exclusions). They are listed so "kept" is visible, not assumed.
	Qualifiers []string `json:"qualifiers,omitempty"`
	// Language is the index hint the engine was asked for, as far as it was recorded.
	Language string `json:"language,omitempty"`
	// CoreTerm is the subject a degraded retry would use, when one applies.
	CoreTerm string `json:"core_term,omitempty"`
}

// Attempt is one request to one source. Keeping every attempt makes a fallback or a
// dropped qualifier visible instead of looking like the first result set.
type Attempt struct {
	Source  string `json:"source"`
	Engine  string `json:"engine"`
	Query   string `json:"query"`
	Params  string `json:"params,omitempty"`
	Outcome string `json:"outcome"`
	Results int    `json:"results"`
	// Note explains why this request differs from the first one (an index hint, a
	// dropped flag). Without it a fallback looks like a repetition.
	Note string `json:"note,omitempty"`
}

// Downgrade records a deliberate simplification of the query.
type Downgrade struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// SearchReport is the account of one search: the query as given and as sent, every
// source and attempt, how it ended, and what to do next when it did not end well.
type SearchReport struct {
	Query QueryTrace `json:"query"`
	// Sources are the configured result pages, in the order they were tried.
	Sources []string `json:"sources"`
	// Attempts is every request actually made, including retries and fallbacks.
	Attempts []Attempt `json:"attempts,omitempty"`
	// Outcome is "OK", "LOW_RELEVANCE" or one of the failure codes.
	Outcome string `json:"outcome"`
	// ParseQuality says whether the returned candidates came from an engine adapter
	// ("exact") or structural inference ("heuristic").
	ParseQuality string     `json:"parse_quality,omitempty"`
	Downgrade    *Downgrade `json:"downgrade,omitempty"`
	Relevance    Relevance  `json:"relevance"`
	// Failure is the classified reason when Outcome is not OK. It carries the same
	// suggestion the model would get from an error, in a payload it can branch on.
	Failure *Failure `json:"failure,omitempty"`
}

// SearchDetailed runs one search and returns both the candidates and the report that
// explains them. A non-nil error means the caller asked something impossible (an
// empty or single-character query, a disabled tool) or cancelled the turn; an
// operational failure — no results, a changed page shape, a challenge, rate limiting,
// a network problem — is reported in the report, because the model needs to choose
// between retrying, rephrasing and reporting the site as unavailable.
func (c *Client) SearchDetailed(ctx context.Context, raw string) (SearchReport, []Result, error) {
	report := SearchReport{Query: QueryTrace{Original: strings.TrimSpace(raw)}}
	if !c.SearchEnabled() {
		return report, nil, errors.New("web search is disabled")
	}
	query, err := SearchQuery(raw)
	if err != nil {
		return report, nil, err
	}
	report.Sources = c.sourceHosts()
	report.Query.Effective = query
	report.Query.Language = queryLanguage(query)
	report.Query.CoreTerm = coreTerm(query)
	report.Query.Qualifiers = qualifiers(query)
	report.Query.Rewrites = rewriteNotes(raw, query)

	results, failure := c.lookUp(ctx, &report, query, len(c.sources))
	if failure == nil && len(report.Query.Qualifiers) == 0 && !matchesCore(results, report.Query.CoreTerm) && coreTerm(query) != query && hasCJK(coreTerm(query)) {
		// Extra qualifiers make this upstream fall back to per-character dictionary
		// pages for a CJK name. Retrying the subject alone is a real strategy, but it
		// answers a narrower question, so it is recorded as a downgrade and the
		// returned results are labelled as answering the subject only. The retry stays
		// on the first source: a refinement is not a second full search.
		core := coreTerm(query)
		if retried, retryFailure := c.lookUp(ctx, &report, core, 1); retryFailure == nil && matchesCore(retried, core) {
			report.Downgrade = &Downgrade{
				From:   query,
				To:     core,
				Reason: "带限定词的查询让上游返回了逐字词典页，改用主体词重搜",
			}
			report.Query.Effective = core
			results = retried
		}
	}
	if results == nil {
		report.Relevance = Relevance{Total: 0}
		if failure != nil {
			report.Outcome = failure.Code
			report.Failure = failure.withSuggestion()
		} else {
			report.Outcome = CodeNoResults
			report.Failure = failureFor(CodeNoResults)
		}
		return report, nil, nil
	}
	if report.Downgrade != nil {
		// The simplification exists because the engine's own order was dominated by
		// the noise it was meant to escape, so the subject's own results are put in
		// front. It is a relevance signal recorded in the report, not a claim that the
		// engine ranked them this way.
		results = coreFirst(results, report.Query.CoreTerm)
		report.Downgrade.Reason += "；并把提到主体词的结果排在前面"
	}
	if len(results) > maxCandidates {
		results = results[:maxCandidates]
	}
	report.Outcome = "OK"
	// Relevance describes the list the model is about to see, not the longer one the
	// page happened to carry.
	report.Relevance = AssessRelevance(report.Query.Effective, results)
	if report.Relevance.Matched == 0 {
		// The list is not an answer: nothing in it mentions the query. Say so with a
		// code instead of letting a page of unrelated titles look like a finding.
		report.Outcome = CodeLowRelevance
		report.Failure = failureFor(CodeLowRelevance)
	}
	return report, results, nil
}

// coreFirst puts the results that mention the subject ahead of those that do not,
// keeping the engine's order inside each group.
func coreFirst(results []Result, core string) []Result {
	if core == "" {
		return results
	}
	matched := make([]Result, 0, len(results))
	rest := make([]Result, 0, len(results))
	for _, result := range results {
		if strings.Contains(result.Title, core) || strings.Contains(result.Snippet, core) {
			matched = append(matched, result)
			continue
		}
		rest = append(rest, result)
	}
	return append(matched, rest...)
}

// failureFor builds a classified failure for an outcome the client detected itself
// (as opposed to one a status code or the transport produced).
func failureFor(code string) *Failure {
	out := &Failure{Stage: StageParse, Code: code}
	switch code {
	case CodeNoResults:
		out.Message = "the engine found nothing for this query"
	case CodeLowRelevance:
		out.Message = "no returned result mentions the query"
	default:
		out.Message = code
	}
	return out.withSuggestion()
}

// lookUp walks the configured sources and, for each, the engine's request variants,
// stopping at the first attempt that returns candidates. Every attempt is recorded.
// A wall (challenge, rate limit, login) stops the walk: repeating it would be the
// hammering the design exists to avoid. Structural and network failures move on to
// the next configured source, which is what a bounded fallback means.
func (c *Client) lookUp(ctx context.Context, report *SearchReport, query string, sources int) ([]Result, *Failure) {
	var best *Failure
	for index, endpoint := range c.sources {
		if index >= sources {
			break
		}
		if ctx.Err() != nil {
			return nil, FailureOf(context.Cause(ctx))
		}
		engine := engineFor(endpoint)
		for _, variant := range engine.Requests(query) {
			results, _, failure, stop := c.attempt(ctx, report, endpoint, engine, query, variant)
			if failure != nil && warnPriority(failure.Code) > warnPriority(codeOf(best)) {
				best = failure
			}
			if stop {
				return nil, failure
			}
			if len(results) > 0 {
				return results, nil
			}
			// "Nothing found" and "the adapter could not read this page" are both
			// reasons to try the engine's next option, and then the next configured
			// source. Other failures stop this source but not the walk.
			if failure != nil && (failure.Code == CodeNoResults || failure.Code == CodeSearchParseFailed) {
				continue
			}
			break
		}
	}
	if best == nil {
		best = failureFor(CodeSearchParseFailed)
	}
	return nil, best
}

// attempt performs exactly one request to one source with one set of engine options.
// stop means "do not try anything else": the site answered as a person-only or
// too-busy wall, or the boundary refused the destination.
func (c *Client) attempt(ctx context.Context, report *SearchReport, endpoint *url.URL, engine Engine, query string, variant EngineRequest) ([]Result, ParseResult, *Failure, bool) {
	target := *endpoint
	values := target.Query()
	values.Set("q", query)
	values.Set("count", "10")
	for name, list := range variant.Params {
		for _, value := range list {
			values.Set(name, value)
		}
	}
	target.RawQuery = values.Encode()
	record := Attempt{Source: target.Hostname(), Engine: engine.Name(), Query: query, Params: variant.Params.Encode(), Note: variant.Note}
	finish := func(outcome string, count int) {
		record.Outcome, record.Results = outcome, count
		report.Attempts = append(report.Attempts, record)
	}

	// A search request is bounded by the public-HTTPS boundary but not by the fetch
	// allowlist: where the engine's own results page redirects is transport, while the
	// allowlist answers "which pages may the model read".
	response, err := c.get(ctx, &target, requestSpec{agent: browserAgent, limit: searchPageLimit, policy: &requestPolicy{allowlist: false}})
	if err != nil {
		failure := FailureOf(err)
		failure.Host = target.Hostname()
		failure.Endpoint = target.Hostname()
		finish(failure.Code, 0)
		stop := failure.Code == CodeChallengeRequired || failure.Code == CodeRateLimited ||
			failure.Code == CodeLoginRequired || failure.Code == CodeAccessDenied ||
			failure.Code == CodePolicyDenied || failure.Code == CodePrivateDestination ||
			failure.Code == CodeInvalidURL
		return nil, ParseResult{}, failure, stop
	}
	if response.Kind != "text/html" {
		failure := &Failure{Stage: StageContent, Code: CodeUnsupportedType, Host: target.Hostname()}
		failure.Message = "the search engine returned " + response.Kind + " instead of a results page"
		finish(failure.Code, 0)
		return nil, ParseResult{}, failure, false
	}
	if response.Truncated {
		failure := &Failure{Stage: StageContent, Code: CodeOutputTruncated, Host: target.Hostname()}
		failure.Message = "the results page exceeded the size limit and was cut, so its result blocks cannot be trusted"
		finish(failure.Code, 0)
		return nil, ParseResult{}, failure, false
	}
	base := responseBase(&target, response)
	body := string(response.Body)
	parsed := ParseResult{}
	matched := ""
	var parseFailure *Failure
	for _, adapter := range adaptersFor(endpoint) {
		candidate, adapterErr := adapter.Parse(base, body)
		if adapterErr != nil {
			parseFailure = FailureOf(adapterErr)
			continue
		}
		if len(candidate.Results) > 0 {
			parsed, matched = candidate, adapter.Name()
			break
		}
		// Keep the most informative empty read: the adapter that at least recognised
		// result blocks says more than one that recognised nothing.
		if candidate.Containers > parsed.Containers {
			parsed = candidate
		}
	}
	if matched != "" {
		record.Engine = matched
		report.ParseQuality = parsed.Quality
		finish("OK", len(parsed.Results))
		return parsed.Results, parsed, nil, false
	}
	// Nothing usable came back. Four unrelated outcomes share this page and they call
	// for different next steps, so they are told apart here rather than merged.
	switch {
	case challengePage("", body):
		failure := &Failure{Stage: StageParse, Code: CodeChallengeRequired, Host: target.Hostname()}
		failure.Message = "the search engine answered with a verification page; a human has to open it and retrying will not help"
		finish(failure.Code, 0)
		return nil, parsed, failure, true
	case noResultsPage(body):
		failure := &Failure{Stage: StageParse, Code: CodeNoResults, Host: target.Hostname()}
		failure.Message = "the search engine found nothing for this query with the requested index"
		finish(failure.Code, 0)
		return nil, parsed, failure, false
	case parsed.Containers > 0:
		failure := &Failure{Stage: StageParse, Code: CodeSearchParseFailed, Host: target.Hostname()}
		failure.Message = "the results page still has result blocks, but no adapter could read a link and title out of them: the engine's markup changed"
		finish(failure.Code, 0)
		return nil, parsed, failure, false
	default:
		failure := parseFailure
		if failure == nil {
			failure = &Failure{Stage: StageParse, Code: CodeSearchParseFailed, Host: target.Hostname()}
		}
		failure.Endpoint = target.Hostname()
		if failure.Code == "" {
			failure.Code = CodeSearchParseFailed
		}
		if failure.Message == "" {
			failure.Message = "the results page no longer matches what this reader can parse, so the engine's markup has changed; this is a tooling problem, not an empty query"
		}
		finish(failure.Code, 0)
		return nil, parsed, failure, false
	}
}

// warnPriority ranks failures so a merged report keeps the most actionable one: a
// challenge says more than a parse failure, which says more than "nothing found".
func warnPriority(code string) int {
	switch code {
	case CodeChallengeRequired:
		return 90
	case CodeRateLimited:
		return 85
	case CodeLoginRequired, CodeAccessDenied:
		return 80
	case CodePrivateDestination, CodePolicyDenied, CodeInvalidURL:
		return 75
	case CodeTLSFailed:
		return 70
	case CodeDNSFailed, CodeConnectTimeout, CodeServerError:
		return 65
	case CodeSearchParseFailed:
		return 60
	case CodeUnsupportedType, CodeOutputTruncated:
		return 55
	case CodeNoResults:
		return 50
	default:
		return 0
	}
}

func codeOf(failure *Failure) string {
	if failure == nil {
		return ""
	}
	return failure.Code
}

// responseBase is the address relative links on the results page resolve against:
// where the bytes came from, or the requested address when the transport did not say.
func responseBase(requested *url.URL, response response) *url.URL {
	if base := response.finalURL(); base != nil {
		return base
	}
	return requested
}

// Search keeps the original one-value contract for callers that only want
// candidates; the classified report is available through SearchDetailed.
func (c *Client) Search(ctx context.Context, query string) ([]Result, error) {
	report, results, err := c.SearchDetailed(ctx, query)
	if err != nil {
		return nil, err
	}
	if report.Outcome != "OK" && report.Outcome != CodeLowRelevance {
		return nil, report.Failure
	}
	return results, nil
}

// SearchSingle performs exactly one engine request against the first configured
// source. Background discovery uses this instead of the interactive search's
// fallbacks and query refinement, because a background turn has no model watching to
// interpret a degraded answer.
func (c *Client) SearchSingle(ctx context.Context, query string) ([]Result, error) {
	if !c.SearchEnabled() {
		return nil, errors.New("web search is disabled")
	}
	query, err := SearchQuery(query)
	if err != nil {
		return nil, err
	}
	report := SearchReport{Query: QueryTrace{Original: query, Effective: query}}
	endpoint := c.sources[0]
	engine := engineFor(endpoint)
	variants := engine.Requests(query)
	results, _, failure, _ := c.attempt(ctx, &report, endpoint, engine, query, variants[0])
	if failure != nil {
		return nil, failure
	}
	return results, nil
}

// --- query handling ---------------------------------------------------------

// singleCJK reports a field that is exactly one CJK ideograph. Models sometimes
// split one unknown term into characters ("大 肥 鱼"); searching that returns
// per-character dictionary pages instead of the term the user meant.
func singleCJK(field string) bool {
	runes := []rune(field)
	if len(runes) != 1 {
		return false
	}
	c := runes[0]
	return c >= 0x3400 && c <= 0x4DBF || c >= 0x4E00 && c <= 0x9FFF || c >= 0xF900 && c <= 0xFAFF
}

// NormalizeQuery collapses whitespace and rejoins a run of spaced single CJK
// characters, so "大 肥 鱼" and "大肥鱼" reach the upstream as the same term.
func NormalizeQuery(query string) string {
	fields := strings.Fields(query)
	out := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		if singleCJK(fields[i]) {
			j := i
			var merged strings.Builder
			for j < len(fields) && singleCJK(fields[j]) {
				merged.WriteString(fields[j])
				j++
			}
			if j-i > 1 {
				out = append(out, merged.String())
				i = j - 1
				continue
			}
		}
		out = append(out, fields[i])
	}
	return strings.Join(out, " ")
}

// SearchQuery validates and repairs a model-supplied query before it reaches
// the upstream, so a single-character lookup is refused instead of answered.
func SearchQuery(raw string) (string, error) {
	query := NormalizeQuery(raw)
	if query == "" {
		return "", errors.New("search query is empty")
	}
	if len(query) > 1024 {
		return "", errors.New("search query exceeds 1024 bytes")
	}
	if singleCJK(query) {
		return "", errors.New("search query is a single character; pass the whole term the user mentioned instead of one character at a time")
	}
	return query, nil
}

// rewriteNotes describes what normalization changed, so the report can say it.
func rewriteNotes(raw, effective string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == effective {
		return nil
	}
	notes := []string{}
	fields := strings.Fields(trimmed)
	if len(fields) > 0 && strings.Join(fields, " ") == effective {
		return []string{"合并了多余空白"}
	}
	merged := 0
	for _, field := range fields {
		if singleCJK(field) {
			merged++
		}
	}
	if merged > 1 {
		notes = append(notes, "把分开输入的中文字符合并成一个词（逐字检索会返回字典页）")
	}
	if len(notes) == 0 {
		notes = append(notes, "去掉了多余空白并按词重整")
	}
	return notes
}

// qualifierPattern finds the constraints a person typed on purpose. They are kept in
// the query and listed in the trace: a search that drops them answers something else.
var qualifierPattern = regexp.MustCompile(`"[^"]{1,80}"|“[^”]{1,80}”|\b(?:site|filetype|inurl|intitle):\S{1,80}|(?:^|\s)-\S{1,80}`)

func qualifiers(query string) []string {
	found := qualifierPattern.FindAllString(query, 12)
	out := make([]string, 0, len(found))
	for _, item := range found {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// queryLanguage names the index hint that follows from the script the query uses.
func queryLanguage(query string) string {
	latin, cjk := latinQuery(query), hasCJK(query)
	switch {
	case cjk && !latin:
		return "zh"
	case latin && !cjk:
		return "en"
	case latin && cjk:
		return "mixed"
	default:
		return ""
	}
}

// latinQuery reports whether a query is mostly Latin script, which is when asking
// an engine for its English index is meaningful.
func latinQuery(query string) bool {
	latin, other := 0, 0
	for _, r := range query {
		switch {
		case r < 0x250:
			if r > 0x7F || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				latin++
			}
		default:
			other++
		}
	}
	return latin > other
}

// hasCJK reports a term containing at least one CJK ideograph.
func hasCJK(term string) bool {
	for _, r := range term {
		if (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0xF900 && r <= 0xFAFF) {
			return true
		}
	}
	return false
}

// coreTerm is the subject a query is really about: the first field long enough
// to be a name, preferring CJK because the upstream degrades on those.
func coreTerm(query string) string {
	fields := strings.Fields(strings.NewReplacer(`"`, " ", `“`, " ", `”`, " ", `「`, " ", `」`, " ").Replace(NormalizeQuery(query)))
	first := ""
	for _, field := range fields {
		runes := 0
		for _, r := range field {
			if (r >= 0x3400 && r <= 0x4DBF) || (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0xF900 && r <= 0xFAFF) {
				runes++
			}
		}
		if first == "" {
			first = field
		}
		if runes >= 2 {
			return field
		}
	}
	return first
}

// matchesCore reports whether any result actually talks about the subject. The
// upstream happily returns per-character dictionary pages for a multi-term CJK
// query, and those never contain the term itself.
func matchesCore(results []Result, core string) bool {
	if core == "" {
		return true
	}
	for _, result := range results {
		if strings.Contains(result.Title, core) || strings.Contains(result.Snippet, core) {
			return true
		}
	}
	return false
}

// parseResults is the adapter call without a document base, kept for the tests that
// pin how one engine's markup is read.
func parseResults(page string) []Result {
	base, err := url.Parse("https://www.bing.com/search")
	if err != nil {
		return []Result{}
	}
	parsed, err := bingEngine{}.Parse(base, page)
	if err != nil {
		return []Result{}
	}
	return parsed.Results
}
