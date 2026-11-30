package webscript

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"chat-agent/internal/webtools"
)

// value is what one step produced. The model sees `data`; the fields beside it are
// how later steps read it. A plan therefore passes handles and references, never
// text: a step that reads a page must be given the page, not an excerpt of it.
type value struct {
	kind       string
	data       any
	page       *webtools.Page
	pageID     string
	items      []any
	searchURLs []string
}

const (
	// maxExcerpt is how much of a page body a handle carries. The rest is one
	// page.content step away, which keeps an open from flooding the transcript.
	maxExcerpt = 600
	// contentDefault bounds one page.content step when the caller gives no limit.
	contentDefault = 3000
	// linksDefault bounds page.links when the caller gives no limit.
	linksDefault = 20
	// findContext is how much text either side of a match is shown.
	findContext   = 160
	maxFindHits   = 12
	searchDefault = 5
	maxSources    = 24
	maxArtifacts  = 12
)

// runner is the state of one plan execution.
type runner struct {
	requestedTarget string
	env             *Environment
	ctx             context.Context
	limits          Limits
	envelope        Envelope
	aliases         map[string]*value
	stepsDone       int
	completed       int
	totalSteps      int
	fetches         int
	sources         []Source
	artifacts       []Artifact
	// firstFailure is kept so a plan that continues past an error still reports it.
	firstFailure *Failure
}

// run executes the steps in order and stops at the first failure unless the call
// asked to continue past one.
func (c *runner) run(request Request) Envelope {
	c.totalSteps = len(request.Steps)
	for index, step := range request.Steps {
		if cause := c.ctx.Err(); cause != nil {
			return c.interrupted(cause)
		}
		result, bad := c.execute(index, step)
		name := stepName(index, step)
		if bad != nil {
			// A step that failed because the run was stopped is not a wrong step: report
			// the interruption with what was completed, not a bogus script error.
			if cause := c.ctx.Err(); cause != nil {
				bad.Step, bad.Op, bad.Alias = index+1, step.Op, step.As
				c.recordStepError(name, bad)
				return c.interrupted(cause)
			}
			bad.Step, bad.Op, bad.Alias = index+1, step.Op, step.As
			c.recordStepError(name, bad)
			if c.firstFailure == nil {
				c.firstFailure = bad
			}
			c.stepsDone = index + 1
			if out := c.checkpoint(); out != nil {
				return *out
			}
			if !request.ContinueOnError {
				return c.partial(bad)
			}
			continue
		}
		if step.As != "" {
			c.aliases[step.As] = result
		}
		c.envelope.Results[name] = result.data
		c.envelope.ResultOrder = append(c.envelope.ResultOrder, name)
		c.stepsDone = index + 1
		c.completed++
		if out := c.checkpoint(); out != nil {
			return *out
		}
	}
	if c.firstFailure != nil {
		// The plan finished its steps but not all of them worked. Calling that a
		// success is how a model reports a table it never read.
		return c.partial(c.firstFailure)
	}
	return c.finish()
}

func (c *runner) checkpoint() *Envelope {
	err := c.env.runtime().ops.progress(c.envelope.OperationID, c.stepsDone, c.artifacts)
	if err == nil {
		return nil
	}
	out := c.partial(failure(StageOperation, CodeOutcomeUnknown, "could not save the step receipt; later steps were stopped"))
	out.Status = StatusOutcomeUnknown
	return &out
}

// recordStepError notes which step failed without giving it a result it never
// produced.
func (c *runner) recordStepError(name string, bad *Failure) {
	if c.envelope.StepErrors == nil {
		c.envelope.StepErrors = map[string]*Failure{}
	}
	c.envelope.StepErrors[name] = bad
}

// finish is the successful reply: everything the plan produced, the state to carry
// forward and where to look next.
func (c *runner) finish() Envelope {
	out := c.envelope
	out.OK = true
	out.Status = StatusSucceeded
	return c.decorate(out)
}

// partial is the honest failure: the steps that finished are kept and the one that
// did not is named. A failed plan is not a rolled-back plan.
func (c *runner) partial(bad *Failure) Envelope {
	out := c.envelope
	out.OK = false
	// "partial" has to mean something: it is only partial when a step actually
	// produced a value. A plan whose first action failed did not partially work.
	if c.completed > 0 {
		out.Status = StatusPartial
	} else {
		out.Status = StatusFailed
	}
	out.Failure = bad
	out.Next = nextFor(bad)
	return c.decorate(out)
}

// interrupted decides what a half-finished plan means. A deadline is a budget the
// caller can adjust; a cancellation means this host cannot say what the far side did
// next, so the caller must query instead of replaying.
func (c *runner) interrupted(cause error) Envelope {
	out := c.envelope
	out.OK = false
	var bad *Failure
	switch {
	case errors.Is(cause, context.DeadlineExceeded):
		out.Status = StatusFailed
		bad = &Failure{
			Stage: StageBudget, Code: CodeBudgetExhausted, Retryable: true,
			Message: fmt.Sprintf("the plan ran out of time after %d of %d steps; the completed steps are included", c.stepsDone, c.totalSteps),
			Step:    c.stepsDone + 1,
		}
	case c.env.runtime().ops.isCancelRequested(c.envelope.OperationID):
		out.Status = StatusCancelled
		bad = &Failure{
			Stage: StageOperation, Code: CodeOperationCancelled,
			Message: fmt.Sprintf("the run was cancelled after %d of %d steps; what they produced is kept", c.stepsDone, c.totalSteps),
			Step:    c.stepsDone + 1,
		}
	default:
		// The caller's connection went away mid-plan, or the turn was interrupted.
		out.Status = StatusOutcomeUnknown
		bad = &Failure{
			Stage: StageOperation, Code: CodeOutcomeUnknown,
			Message: fmt.Sprintf("the call ended before the plan did, after %d of %d steps; query the operation by id before running the plan again", c.stepsDone, c.totalSteps),
			Step:    c.stepsDone + 1,
		}
	}
	out.Failure = bad
	out.Next = nextFor(bad)
	return c.decorate(out)
}

// decorate adds the provenance and state a reply always carries, in one place, so a
// new exit path cannot forget them.
func (c *runner) decorate(out Envelope) Envelope {
	if len(c.sources) > 0 {
		out.Sources = c.sources
	}
	if len(c.artifacts) > 0 {
		out.Artifacts = c.artifacts
	}
	if len(c.envelope.State) > 0 {
		out.State = c.envelope.State
		out.StateSHA256 = stateDigest(c.envelope.State)
	}
	if out.Status == StatusSucceeded {
		out.Next = "references and page_id stay valid until that address is opened again; put the ones you need into state so the next call can continue without re-fetching"
	}
	return out
}

// execute dispatches one step. Every branch returns either a value or one coded
// failure; nothing here can panic on a missing alias because the plan validator
// already refused those plans, and the accessors below still check.
func (c *runner) execute(index int, step Step) (*value, *Failure) {
	switch step.Op {
	case OpWebInfo:
		return c.webInfo(), nil
	case OpWebSearch:
		return c.webSearch(index, step)
	case OpPageOpen, OpDownload:
		address, bad := c.targetURL(index, step)
		if bad != nil {
			return nil, bad
		}
		if step.Op == OpDownload {
			return c.download(index, step, address)
		}
		return c.pageOpen(index, step, address)
	case OpPageUse:
		return c.pageUse(index, step)
	case OpPageOutline:
		return c.pageOutline(index, step)
	case OpPageContent:
		return c.pageContent(index, step)
	case OpPageLinks:
		return c.pageLinks(index, step)
	case OpPageTable:
		return c.pageTable(index, step)
	case OpPageFind:
		return c.pageFind(index, step)
	case OpPageFollow:
		return c.pageFollow(index, step)
	case OpScreenshot:
		return c.screenshot(index, step)
	case OpLocator:
		return c.locate(index, step)
	case OpDataFilter, OpDataSort, OpDataProject, OpDataTake, OpDataCount:
		return c.transform(index, step)
	case OpExport:
		return c.export(index, step)
	case OpArtifacts:
		// Read from the runner, not the envelope: the envelope only receives the
		// artifact list once the plan is done.
		return &value{kind: kindObject, data: map[string]any{"artifacts": c.artifacts, "count": len(c.artifacts)}}, nil
	case OpWorkspaceRead:
		return c.workspaceRead(index, step)
	case OpWorkspaceList:
		return c.workspaceList(index, step)
	case OpStateSet:
		return c.stateSet(index, step)
	}
	return nil, stepError(index, step, "unknown op")
}

func (c *runner) targetURL(index int, step Step) (string, *Failure) {
	if step.From == "" {
		return strings.TrimSpace(step.URL), nil
	}
	hits, bad := c.alias(index, step)
	if bad != nil {
		return "", bad
	}
	if step.Index < 0 || step.Index >= len(hits.searchURLs) {
		return "", stepError(index, step, "index does not select a usable search result; check the search report or supply a URL")
	}
	return hits.searchURLs[step.Index], nil
}

// stepFailure stamps a failure with the plan position, so a network failure deep in a
// plan still says which step it was.
func stepFailure(index int, step Step, bad *Failure) *Failure {
	bad.Step, bad.Op, bad.Alias = index+1, step.Op, step.As
	return bad
}

func stepName(index int, step Step) string {
	if step.As != "" {
		return step.As
	}
	return fmt.Sprintf("step%d", index+1)
}

// alias returns one earlier step's value.
func (c *runner) alias(index int, step Step) (*value, *Failure) {
	entry, ok := c.aliases[step.From]
	if !ok || entry == nil {
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep,
			fmt.Sprintf("from %q is not the alias of an earlier step in this call; aliases do not survive across calls, so restore the page with page.use and reuse its new alias", step.From)))
	}
	return entry, nil
}

// pageOf returns the page value a step reads from, refusing any other kind.
func (c *runner) pageOf(index int, step Step) (*value, *Failure) {
	entry, bad := c.alias(index, step)
	if bad != nil {
		return nil, bad
	}
	if entry.kind != kindPage || entry.page == nil {
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep,
			fmt.Sprintf("from %q holds a %s value, not a page: use page.open, page.use or page.follow for that alias", step.From, entry.kind)))
	}
	return entry, nil
}

// fetch reads a page through the bound endpoint and stores its observation.
func (c *runner) fetch(index int, step Step, url string) (*webtools.Page, string, *Failure) {
	if c.env.Source == nil {
		return nil, "", stepFailure(index, step, failure(webtools.StagePolicy, webtools.CodePolicyDenied, "no web client is attached to this call, so no address can be opened"))
	}
	if c.fetches >= c.limits.MaxFetches {
		return nil, "", stepFailure(index, step, &Failure{
			Stage: StageBudget, Code: CodeBudgetExhausted,
			Message: fmt.Sprintf("this plan already fetched %d pages, which is the limit; continue in a second call with the page handles you have", c.fetches),
		})
	}
	c.fetches++
	fetch := c.env.Source.Fetch
	if browser := c.env.browser(); browser != nil {
		switch c.requestedTarget {
		case TargetBrowser:
			fetch = browser.FetchBrowser
		case TargetStatic, "":
			fetch = browser.FetchStatic
		}
	}
	page, err := fetch(c.ctx, url)
	if err != nil {
		return nil, "", stepFailure(index, step, classify(err))
	}
	if page.FetchedAt == "" {
		page.FetchedAt = c.env.now().UTC().Format(time.RFC3339)
	}
	id, revision := c.env.pages().Put(c.env.Session, page)
	if id == "" {
		return nil, "", stepFailure(index, step, failure(StageOperation, CodeUnknownRef, "could not allocate a page handle"))
	}
	via := pageBackend(page)
	if page.Rendered {
		c.envelope.Target = TargetBrowser
	}
	c.addSource(Source{
		URL: page.URL, Via: via, PageID: id, Revision: revision,
		Kind: page.Kind, Bytes: page.Bytes,
		FetchedAt: page.FetchedAt, Step: stepName(index, step),
	})
	page.PageID, page.Revision = id, revision
	return &page, id, nil
}

func pageBackend(page webtools.Page) string {
	if page.Rendered {
		return "dynamic-browser"
	}
	return "static-http"
}

func (c *runner) addSource(source Source) {
	if len(c.sources) >= maxSources {
		return
	}
	c.sources = append(c.sources, source)
}

// pageValue projects one observation for the model. The page id and revision are how
// a later call names it; the excerpt is only enough to decide what to read next.
func pageValue(page *webtools.Page, id string) *value {
	return &value{kind: kindPage, page: page, pageID: id, data: map[string]any{
		"page_id":       id,
		"revision":      page.Revision,
		"citation":      webtools.PageCitation(id, page.Revision),
		"observed_at":   page.FetchedAt,
		"evidence":      "page_text",
		"url":           page.URL,
		"title":         clip(page.Title, 200),
		"kind":          page.Kind,
		"parse_quality": page.Parse,
		"text_bytes":    page.TextBytes,
		"link_count":    page.LinkCount,
		"table_count":   page.TableCount,
		"truncated":     page.Truncated,
		"rendered":      page.Rendered,
		"excerpt":       clip(page.Content, maxExcerpt),
		"next":          "read it with page.outline, page.content, page.links, page.table or page.find, using this step's alias in \"from\"",
	}}
}

func (c *runner) webInfo() *value {
	searchable := c.env.Source != nil && c.env.Source.SearchEnabled()
	browser := c.env.browser()
	browserConfigured := browser != nil && browser.BrowserEnabled()
	return &value{kind: kindObject, data: map[string]any{
		"protocol":         Protocol,
		"target":           TargetStatic,
		"execution_target": c.env.ExecutionTarget,
		"search_available": searchable,
		"backends": []any{
			map[string]any{
				"name": "static-http", "available": c.env.Source != nil,
				"notes": "the host's public HTTP(S) egress rules apply at every hop, with bounded size and time",
			},
			map[string]any{
				"name": "dynamic-browser", "available": browserConfigured,
				"notes": "uses a configured worker for read-only rendering, with same-origin resource requests mediated by the host",
			},
		},
		"workspace": c.env.Files.Status(),
		"limits": map[string]any{
			"steps": c.limits.MaxSteps, "fetches": c.limits.MaxFetches,
			"content_bytes_per_step": c.limits.MaxContent, "links_per_step": c.limits.MaxLinks,
			"state_bytes": c.limits.MaxStateBytes, "export_bytes": c.limits.MaxExportBytes,
			"deadline_seconds": int(c.limits.DefaultDeadline.Seconds()),
		},
		"page_store": map[string]any{"kept": c.env.pages().Count(c.env.Session), "limit": webtools.MaxObservationsPerSession},
		"ops":        OpNames,
	}}
}

func (c *runner) webSearch(index int, step Step) (*value, *Failure) {
	if c.env.Source == nil || !c.env.Source.SearchEnabled() {
		return nil, stepFailure(index, step, failure(webtools.StagePolicy, webtools.CodePolicyDenied, "web search is not configured on this host; open a known address with page.open instead"))
	}
	query, err := webtools.SearchQuery(step.Query)
	if err != nil {
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep, err.Error()))
	}
	if c.fetches >= c.limits.MaxFetches {
		return nil, stepFailure(index, step, failure(StageBudget, CodeBudgetExhausted, "the plan's fetch budget is exhausted"))
	}
	c.fetches++
	var results []webtools.Result
	var report *webtools.SearchReport
	if client, ok := c.env.Source.(interface {
		SearchDetailed(context.Context, string) (webtools.SearchReport, []webtools.Result, error)
	}); ok {
		details, candidates, err := client.SearchDetailed(c.ctx, step.Query)
		if err != nil {
			return nil, stepFailure(index, step, classify(err))
		}
		if details.Outcome != "OK" && details.Outcome != webtools.CodeLowRelevance && details.Failure != nil {
			return nil, stepFailure(index, step, classify(details.Failure))
		}
		report, results = &details, candidates
	} else {
		var err error
		results, err = c.env.Source.Search(c.ctx, query)
		if err != nil {
			return nil, stepFailure(index, step, classify(err))
		}
	}
	limit := step.Limit
	if limit <= 0 {
		limit = searchDefault
	}
	limit = min(limit, c.limits.MaxSearch)
	items := make([]any, 0, min(len(results), limit))
	urls := make([]string, 0, cap(items))
	for _, result := range results {
		if len(items) >= limit {
			break
		}
		items = append(items, map[string]any{
			"title":   clip(result.Title, 160),
			"url":     clip(result.URL, 300),
			"snippet": clip(result.Snippet, 400),
		})
		urls = append(urls, result.URL)
		c.addSource(Source{URL: result.URL, Via: "search-summary", Step: stepName(index, step)})
	}
	data := map[string]any{
		"query":     query,
		"relevance": webtools.AssessRelevance(query, results),
		"returned":  len(items),
		"results":   items,
		"evidence":  "search_summary",
		"next":      "open a suitable result with page.open, from this step's alias and a zero-based index",
	}
	if report != nil {
		data["search_report"] = report
		if report.Outcome == webtools.CodeLowRelevance {
			data["next"] = "results have low relevance; refine the query or use a suitable explicit address"
			urls = nil
		}
	}
	return &value{kind: kindSearch, data: data, items: items, searchURLs: urls}, nil
}

func (c *runner) pageOpen(index int, step Step, url string) (*value, *Failure) {
	entry, id, bad := c.fetch(index, step, url)
	if bad != nil {
		return nil, bad
	}
	return pageValue(entry, id), nil
}

func (c *runner) pageUse(index int, step Step) (*value, *Failure) {
	entry, ok := c.env.pages().Get(c.env.Session, step.PageID)
	if !ok {
		return nil, stepFailure(index, step, errPageGone())
	}
	if step.Revision > 0 && step.Revision != entry.Revision {
		return nil, stepFailure(index, step, errStaleRef())
	}
	c.addSource(Source{URL: entry.URL, Via: pageBackend(entry), PageID: entry.PageID, Revision: entry.Revision,
		Kind: entry.Kind, Bytes: entry.Bytes, FetchedAt: entry.FetchedAt, Step: stepName(index, step)})
	return pageValue(&entry, step.PageID), nil
}

func (c *runner) pageOutline(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	entry := source.page
	headings := make([]any, 0, len(entry.Headings))
	for _, heading := range entry.Headings {
		headings = append(headings, map[string]any{"level": heading.Level, "text": clip(heading.Text, 200)})
	}
	tables := make([]any, 0, len(entry.Tables))
	for position, table := range entry.Tables {
		tables = append(tables, map[string]any{
			"ref":       webtools.PageReference(source.pageID, entry.Revision, strconv.Itoa(position)),
			"caption":   clip(table.Caption, 160),
			"row_count": len(table.Rows),
			"truncated": table.Truncated,
		})
	}
	return &value{kind: kindObject, data: map[string]any{
		"title": clip(entry.Title, 200), "kind": entry.Kind, "text_bytes": entry.TextBytes,
		"headings": headings, "table_count": entry.TableCount, "tables": tables,
		"next": "page.content reads the text, page.table takes one table by its ref, page.links lists where to go",
	}}, nil
}

func (c *runner) pageContent(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	text := source.page.Content
	total := len(text)
	limit := step.Limit
	if limit <= 0 {
		limit = contentDefault
	}
	limit = min(limit, c.limits.MaxContent)
	offset := min(max(step.Offset, 0), total)
	if offset >= total {
		// Running off the end is the end, not an error: next_offset lands here.
		return &value{kind: kindText, data: map[string]any{
			"text": "", "offset": total, "next_offset": total, "total_bytes": total, "eof": true,
		}}, nil
	}
	// Neither end may split a character, or the caller loses the rune that straddles
	// the cut without either step showing it.
	for offset > 0 && !isRuneStart(text[offset]) {
		offset--
	}
	end := min(offset+limit, total)
	for end > offset && end < total && !isRuneStart(text[end]) {
		end--
	}
	data := map[string]any{
		"text": text[offset:end], "offset": offset, "next_offset": end,
		"total_bytes": total, "eof": end >= total,
	}
	if end < total {
		data["next"] = fmt.Sprintf("continue with page.content, offset=%d", end)
	}
	return &value{kind: kindText, data: data}, nil
}

func (c *runner) pageLinks(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	entry := source.page
	limit := step.Limit
	if limit <= 0 {
		limit = linksDefault
	}
	limit = min(limit, c.limits.MaxLinks)
	filter := strings.ToLower(strings.TrimSpace(step.Filter))
	items := make([]any, 0, min(len(entry.Links), limit))
	for _, link := range entry.Links {
		if filter != "" && !strings.Contains(strings.ToLower(link.Text+" "+link.URL), filter) {
			continue
		}
		if len(items) >= limit {
			break
		}
		items = append(items, map[string]any{
			"ref":     webtools.PageReference(source.pageID, entry.Revision, link.Ref),
			"text":    clip(link.Text, 120),
			"url":     clip(link.URL, 300),
			"context": clip(link.Context, 120),
		})
	}
	data := map[string]any{
		"links": items, "returned": len(items), "link_count": entry.LinkCount,
		"next": "follow one with page.follow and its ref, or narrow this step with filter",
	}
	// The links value keeps the page so a locator can still resolve references from the
	// full observation, and keeps the items so a data step can filter them.
	return &value{kind: kindLinks, data: data, page: entry, pageID: source.pageID, items: items}, nil
}

func (c *runner) pageTable(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	entry := source.page
	position := step.Index
	if step.Ref != "" {
		refPage, revision, local, ok := webtools.SplitPageReference(step.Ref)
		if !ok {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "ref is not a reference this tool issued; take one from page.outline"))
		}
		if refPage != source.pageID {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "that table reference belongs to a different page"))
		}
		if revision != entry.Revision {
			return nil, stepFailure(index, step, errStaleRef())
		}
		parsed, err := strconv.Atoi(local)
		if err != nil {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "ref is not a table reference"))
		}
		position = parsed
	}
	if position < 0 || position >= len(entry.Tables) {
		return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, fmt.Sprintf("that page has %d tables; take a ref from page.outline", len(entry.Tables))))
	}
	table := entry.Tables[position]
	rows := make([]any, 0, len(table.Rows))
	for _, row := range table.Rows {
		cells := make([]any, 0, len(row))
		for _, cell := range row {
			cells = append(cells, clip(cell, 200))
		}
		rows = append(rows, cells)
	}
	data := map[string]any{
		"caption": clip(table.Caption, 160), "rows": rows, "row_count": len(table.Rows),
		"truncated": table.Truncated, "ref": webtools.PageReference(source.pageID, entry.Revision, strconv.Itoa(position)),
		"next": "data.filter and data.sort narrow these rows; artifacts.export writes them as csv",
	}
	return &value{kind: kindRows, data: data, page: entry, pageID: source.pageID, items: rows}, nil
}

func (c *runner) pageFind(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	content := source.page.Content
	haystack := strings.ToLower(content)
	query := strings.TrimSpace(step.Query)
	needle := strings.ToLower(query)
	items := make([]any, 0, maxFindHits)
	from := 0
	for len(items) < maxFindHits {
		at := strings.Index(haystack[from:], needle)
		if at < 0 {
			break
		}
		start := from + at
		end := start + len(needle)
		left, right := max(start-findContext, 0), min(end+findContext, len(content))
		items = append(items, map[string]any{"offset": start, "text": clip(content[left:right], 400)})
		from = end
	}
	data := map[string]any{
		"query": query, "matches": items, "hit_count": len(items), "more": len(items) == maxFindHits,
		"next": "read around the first offset with page.content",
	}
	if len(items) == 0 {
		data["next"] = "the phrase is not in the readable text of this page; the page may need rendering, or the words differ"
	}
	return &value{kind: kindMatches, data: data, page: source.page, pageID: source.pageID, items: items}, nil
}

func (c *runner) pageFollow(index int, step Step) (*value, *Failure) {
	source, bad := c.pageOf(index, step)
	if bad != nil {
		return nil, bad
	}
	entry := source.page
	target := strings.TrimSpace(step.URL)
	if step.Ref != "" {
		refPage, revision, local, ok := webtools.SplitPageReference(step.Ref)
		if !ok {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "ref is not a reference this tool issued; take one from page.links"))
		}
		if refPage != source.pageID {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "that link reference belongs to a different page"))
		}
		if revision != entry.Revision {
			return nil, stepFailure(index, step, errStaleRef())
		}
		target = ""
		for _, link := range entry.Links {
			if link.Ref != local {
				continue
			}
			if link.URL == "" {
				return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "that link has no address this host can open"))
			}
			target = link.URL
			break
		}
		if target == "" {
			return nil, stepFailure(index, step, errStaleRef())
		}
	}
	if target == "" {
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep, "this step needs a ref from page.links or an explicit url"))
	}
	return c.pageOpen(index, step, target)
}

// locate answers "which of the things I just saw did you mean" without opening
// anything. A static page has no DOM, so this is honestly a selection over the
// observed snapshot: no CSS claim, no clicking, and more than one match returns the
// candidates instead of quietly taking the first.
func (c *runner) locate(index int, step Step) (*value, *Failure) {
	entry, bad := c.alias(index, step)
	if bad != nil {
		return nil, bad
	}
	want := step.Field
	if want == "" {
		want = "link"
	}
	var items []any
	switch entry.kind {
	case kindPage:
		if entry.page == nil {
			return nil, stepFailure(index, step, errPageGone())
		}
		if want == "table" {
			for position, table := range entry.page.Tables {
				items = append(items, map[string]any{
					"ref":       webtools.PageReference(entry.pageID, entry.page.Revision, strconv.Itoa(position)),
					"caption":   clip(table.Caption, 160),
					"row_count": len(table.Rows),
				})
			}
		} else {
			for _, link := range entry.page.Links {
				items = append(items, map[string]any{
					"ref":  webtools.PageReference(entry.pageID, entry.page.Revision, link.Ref),
					"text": clip(link.Text, 120),
					"url":  clip(link.URL, 300),
				})
			}
		}
	case kindLinks, kindTables:
		if want == "table" && entry.kind != kindTables {
			return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep, "from holds links, not tables"))
		}
		if want == "link" && entry.kind != kindLinks {
			return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep, "from holds tables, not links"))
		}
		items = entry.items
	default:
		return nil, stepFailure(index, step, failure(StageScript, CodeInvalidStep,
			fmt.Sprintf("from holds a %s value; locator works on a page or on a links/tables result", entry.kind)))
	}
	filter := strings.ToLower(strings.TrimSpace(step.Filter))
	matched := make([]any, 0, len(items))
	for _, item := range items {
		if filter != "" && !strings.Contains(strings.ToLower(locatorText(item)), filter) {
			continue
		}
		matched = append(matched, item)
	}
	limit := step.Limit
	if limit <= 0 {
		limit = 8
	}
	limit = min(limit, 20)
	candidates := matched
	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	data := map[string]any{
		"kind": want, "count": len(matched), "candidates": candidates,
		"next": "pass a candidate's ref to page.follow or page.table",
	}
	switch {
	case step.Ref != "":
		selected, ok := findRef(matched, step.Ref)
		if !ok {
			return nil, stepFailure(index, step, failure(StageScript, CodeUnknownRef, "no match in this value carries that ref"))
		}
		data["selected"], data["ambiguous"] = selected, false
	case len(matched) == 1:
		data["selected"], data["ambiguous"] = matched[0], false
	case len(matched) == 0:
		data["selected"], data["ambiguous"] = nil, false
		data["next"] = "nothing matched; widen filter, or list the page's links with page.links"
	default:
		// Several matches and no reference: answer with the candidates instead of
		// picking one. Choosing for the caller is how the wrong link gets followed.
		data["selected"], data["ambiguous"] = nil, true
		data["next"] = "more than one match: narrow filter, or pass the ref of the one you want"
	}
	return &value{kind: kindLocator, data: data, page: entry.page, pageID: entry.pageID, items: matched}, nil
}

func (c *runner) workspaceRead(index int, step Step) (*value, *Failure) {
	text, size, digest, truncated, err := c.env.Files.Read(step.Path)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	data := map[string]any{
		"path": step.Path, "text": text, "bytes": size, "sha256": digest, "truncated": truncated,
		"next": "pass this sha256 as expected_sha256 when an export replaces this file",
	}
	return &value{kind: kindText, data: data}, nil
}

func (c *runner) workspaceList(index int, step Step) (*value, *Failure) {
	path := step.Path
	if path == "" {
		path = "."
	}
	names, err := c.env.Files.List(path)
	if err != nil {
		return nil, stepFailure(index, step, classify(err))
	}
	names = listNames(names, step.Filter)
	items := make([]any, 0, len(names))
	for _, name := range names {
		items = append(items, name)
	}
	return &value{kind: kindList, data: map[string]any{"path": path, "entries": items, "count": len(items)}, items: items}, nil
}

func (c *runner) stateSet(index int, step Step) (*value, *Failure) {
	if c.envelope.State == nil {
		c.envelope.State = map[string]any{}
	}
	c.envelope.State[step.Key] = step.Value
	if bad := checkState(c.envelope.State, c.limits.MaxStateBytes); bad != nil {
		delete(c.envelope.State, step.Key)
		return nil, stepFailure(index, step, bad)
	}
	return &value{kind: kindObject, data: map[string]any{"key": step.Key, "state_bytes": len(c.envelope.State)}}, nil
}

// locatorText is the searchable projection of one item for locator filters.
func locatorText(item any) string {
	switch typed := item.(type) {
	case map[string]any:
		var out strings.Builder
		for _, key := range []string{"text", "caption", "title", "url"} {
			if text, ok := typed[key].(string); ok {
				out.WriteString(text)
				out.WriteByte(' ')
			}
		}
		return out.String()
	case string:
		return typed
	case []any:
		var out strings.Builder
		for _, cell := range typed {
			out.WriteString(fmt.Sprint(cell))
			out.WriteByte(' ')
		}
		return out.String()
	}
	return fmt.Sprint(item)
}

// findRef selects the one candidate carrying an exact reference.
func findRef(items []any, ref string) (any, bool) {
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if value, ok := object["ref"].(string); ok && value == ref {
			return object, true
		}
	}
	return nil, false
}
