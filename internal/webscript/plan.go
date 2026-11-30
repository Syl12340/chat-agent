package webscript

import (
	"fmt"
	"strings"
)

// A plan is an ordered list of steps. Each step is one host action over one of the
// injected objects, and the step vocabulary is closed: an unknown op is refused by
// name instead of being passed anywhere. This is the whole safety argument of the
// declarative form - what a model can express is exactly this list, so there is no
// live object graph, no host filesystem handle and no socket to reach for.
//
// The dotted names are the SDK surface the design document describes: web, page,
// locator, data, artifacts, workspace. They are step names, not tools: the catalog
// grows by one entry, not by twenty-one.
const (
	OpWebSearch     = "web.search"
	OpWebInfo       = "web.info"
	OpPageOpen      = "page.open"
	OpPageUse       = "page.use"
	OpPageOutline   = "page.outline"
	OpPageContent   = "page.content"
	OpPageLinks     = "page.links"
	OpPageTable     = "page.table"
	OpPageFind      = "page.find"
	OpPageFollow    = "page.follow"
	OpScreenshot    = "page.screenshot"
	OpLocator       = "locator.query"
	OpDataFilter    = "data.filter"
	OpDataSort      = "data.sort"
	OpDataProject   = "data.project"
	OpDataTake      = "data.take"
	OpDataCount     = "data.count"
	OpExport        = "artifacts.export"
	OpArtifacts     = "artifacts.list"
	OpWorkspaceRead = "workspace.read"
	OpWorkspaceList = "workspace.list"
	OpDownload      = "workspace.download"
	OpStateSet      = "state.set"
)

// OpNames is the discoverable vocabulary, in the order web.info and help report it.
var OpNames = []string{
	OpWebSearch, OpWebInfo,
	OpPageOpen, OpPageUse, OpPageOutline, OpPageContent, OpPageLinks, OpPageTable, OpPageFind, OpPageFollow, OpScreenshot,
	OpLocator,
	OpDataFilter, OpDataSort, OpDataProject, OpDataTake, OpDataCount,
	OpExport, OpArtifacts,
	OpWorkspaceRead, OpWorkspaceList, OpDownload,
	OpStateSet,
}

// The value kinds a step produces. They exist so a plan is checked against itself
// before anything is fetched: "page.content from a links result" is a mistake in the
// script, and the caller should learn that from the plan, not from a failed HTTP
// request.
const (
	kindPage    = "page"
	kindSearch  = "search"
	kindLinks   = "links"
	kindTables  = "tables"
	kindRows    = "rows"
	kindMatches = "matches"
	kindText    = "text"
	kindList    = "list"
	kindObject  = "object"
	kindNumber  = "number"
	kindLocator = "locator"
)

// stepProducedKind answers, per op, what the alias will hold.
func stepProducedKind(op string) string {
	switch op {
	case OpWebSearch:
		return kindSearch
	case OpPageOpen, OpPageUse, OpPageFollow:
		return kindPage
	case OpPageOutline, OpScreenshot, OpExport, OpArtifacts, OpWorkspaceRead, OpWorkspaceList, OpDownload, OpStateSet, OpWebInfo:
		return kindObject
	case OpPageTable:
		return kindRows
	case OpPageContent:
		return kindText
	case OpPageLinks:
		return kindLinks
	case OpPageFind:
		return kindMatches
	case OpLocator:
		return kindLocator
	case OpDataCount:
		return kindNumber
	case OpDataFilter, OpDataSort, OpDataProject, OpDataTake:
		return kindList
	}
	return ""
}

// Step is one host action. The fields are the union of what the ops accept; the
// per-op validator below decides which ones are meaningful, and ParseRequest has
// already rejected a field name that does not exist at all.
type Step struct {
	Op             string   `json:"op"`
	As             string   `json:"as,omitempty"`
	From           string   `json:"from,omitempty"`
	URL            string   `json:"url,omitempty"`
	PageID         string   `json:"page_id,omitempty"`
	Revision       int      `json:"revision,omitempty"`
	Ref            string   `json:"ref,omitempty"`
	Index          int      `json:"index,omitempty"`
	Filter         string   `json:"filter,omitempty"`
	Query          string   `json:"query,omitempty"`
	Offset         int      `json:"offset,omitempty"`
	Limit          int      `json:"limit,omitempty"`
	Name           string   `json:"name,omitempty"`
	Path           string   `json:"path,omitempty"`
	Format         string   `json:"format,omitempty"`
	Field          string   `json:"field,omitempty"`
	Fields         []string `json:"fields,omitempty"`
	Desc           bool     `json:"desc,omitempty"`
	Key            string   `json:"key,omitempty"`
	Value          any      `json:"value,omitempty"`
	ExpectedSHA256 string   `json:"expected_sha256,omitempty"`
}

// stepError builds the failure for a mistake in one step, naming its position and
// the field at fault: a plan can be long, and "invalid step" alone does not help.
func stepError(index int, step Step, message string) *Failure {
	out := &Failure{
		Stage:   StageScript,
		Code:    CodeInvalidStep,
		Message: fmt.Sprintf("step %d (%s): %s", index+1, step.Op, message),
		Step:    index + 1,
		Op:      step.Op,
		Alias:   step.As,
	}
	if step.As != "" {
		out.Message = fmt.Sprintf("step %d %q (%s): %s", index+1, step.As, step.Op, message)
	}
	return out
}

// validatePlan checks a plan against itself before any host action runs. Everything
// that can be known statically is refused statically: unknown ops, ambiguous alias
// names, a `from` that does not exist yet, a step that reads a page from something
// that is not a page, and fields an op would otherwise ignore.
func validatePlan(steps []Step, limits Limits) *Failure {
	if len(steps) == 0 {
		return failure(StageScript, CodeInvalidRequest, "a run needs at least one step; see web_script(action=\"help\", topic=\"ops\") for the step list")
	}
	if len(steps) > limits.MaxSteps {
		return failure(StageScript, CodeBudgetExhausted, fmt.Sprintf("a plan may have at most %d steps; split the work into several calls", limits.MaxSteps))
	}
	aliases := map[string]string{} // alias -> produced kind
	for index := range steps {
		step := steps[index]
		if _, known := producedKindExists(step.Op); !known {
			return &Failure{
				Stage:   StageScript,
				Code:    CodeUnknownOp,
				Message: fmt.Sprintf("step %d: unknown op %q; the step list is: %s", index+1, step.Op, strings.Join(OpNames, ", ")),
				Step:    index + 1,
				Op:      step.Op,
			}
		}
		if step.As != "" {
			if !validAlias(step.As) {
				return stepError(index, step, "an alias must be 1-24 lowercase letters, digits or underscores and start with a letter")
			}
			if _, taken := aliases[step.As]; taken {
				return stepError(index, step, "that alias is already used by an earlier step")
			}
		}
		if step.From != "" {
			kind, ok := aliases[step.From]
			if !ok {
				return stepError(index, step, fmt.Sprintf("from %q is not the alias of an earlier step", step.From))
			}
			if !sourceKindAllowed(step.Op, kind) {
				return stepError(index, step, fmt.Sprintf("from %q holds a %s value, which this op cannot read; %s", step.From, kind, sourceKindHint(step.Op)))
			}
		}
		if bad := validateStepFields(index, step, limits); bad != nil {
			return bad
		}
		if step.As != "" {
			aliases[step.As] = stepProducedKind(step.Op)
		}
	}
	return nil
}

func producedKindExists(op string) (string, bool) {
	kind := stepProducedKind(op)
	return kind, kind != ""
}

// sourceKindAllowed is the static half of "this step reads that value".
func sourceKindAllowed(op, kind string) bool {
	switch op {
	case OpPageOpen, OpDownload:
		return kind == kindSearch
	case OpPageOutline, OpPageContent, OpPageLinks, OpPageTable, OpPageFind, OpPageFollow, OpScreenshot:
		return kind == kindPage
	case OpLocator:
		return kind == kindPage || kind == kindLinks || kind == kindTables
	case OpDataFilter, OpDataSort, OpDataProject, OpDataTake, OpDataCount:
		switch kind {
		case kindLinks, kindTables, kindRows, kindMatches, kindSearch, kindList, kindLocator:
			return true
		}
		return false
	case OpExport:
		return true
	}
	return false
}

func sourceKindHint(op string) string {
	switch op {
	case OpPageOpen, OpDownload:
		return "use the alias of web.search and the zero-based index of the result"
	case OpPageOutline, OpPageContent, OpPageLinks, OpPageTable, OpPageFind, OpPageFollow, OpScreenshot:
		return "it needs a page: open or restore one with page.open, page.use or page.follow"
	case OpLocator:
		return "it needs a page or a links result"
	case OpDataFilter, OpDataSort, OpDataProject, OpDataTake, OpDataCount:
		return "it needs a list: page.links, page.table, page.find, web.search, data.filter or workspace.list"
	}
	return "give it a value of the kind its op reads"
}

// validateStepFields refuses a field the op would silently ignore, and enforces the
// arguments that must be present. A field carried "just in case" is otherwise how a
// model believes it filtered a table when it did not.
func validateStepFields(index int, step Step, limits Limits) *Failure {
	needs := func(condition bool, message string) *Failure {
		if condition {
			return nil
		}
		return stepError(index, step, message)
	}
	checkLimit := func(maximum int) *Failure {
		if step.Limit < 0 {
			return stepError(index, step, "limit cannot be negative")
		}
		if step.Limit > maximum {
			return stepError(index, step, fmt.Sprintf("limit may be at most %d", maximum))
		}
		return nil
	}
	switch step.Op {
	case OpWebSearch:
		if bad := needs(strings.TrimSpace(step.Query) != "", "query is required"); bad != nil {
			return bad
		}
		return checkLimit(20)
	case OpWebInfo, OpArtifacts:
		return nil
	case OpPageOpen, OpDownload:
		hasURL := strings.TrimSpace(step.URL) != ""
		if hasURL == (step.From != "") {
			return stepError(index, step, "provide either a url or a web.search alias in from with a zero-based index")
		}
		if step.From != "" && step.Index < 0 {
			return stepError(index, step, "index cannot be negative")
		}
		if hasURL && (len(step.URL) > 2048 || step.Index != 0) {
			return stepError(index, step, "url accepts an address of up to 2048 bytes without a result index")
		}
		if step.Op == OpDownload {
			if step.Path == "" || len(step.Path) > 200 {
				return stepError(index, step, "download requires a relative workspace path up to 200 bytes")
			}
		}
		return nil
	case OpPageUse:
		return needs(strings.TrimSpace(step.PageID) != "", "page_id is required; take it from an earlier page.open result or from state")
	case OpPageOutline:
		return needs(step.From != "", "from is required: the alias of a page step")
	case OpScreenshot:
		if bad := needs(step.From != "", "from must name an observed page"); bad != nil {
			return bad
		}
		return needs(strings.HasSuffix(strings.ToLower(step.Path), ".png") && len(step.Path) <= 200,
			"path must be a relative .png workspace path up to 200 bytes")
	case OpPageContent:
		if bad := needs(step.From != "", "from is required: the alias of a page step"); bad != nil {
			return bad
		}
		if step.Offset < 0 {
			return stepError(index, step, "offset cannot be negative")
		}
		return checkLimit(limits.MaxContent)
	case OpPageLinks:
		if bad := needs(step.From != "", "from is required: the alias of a page step"); bad != nil {
			return bad
		}
		return checkLimit(limits.MaxLinks)
	case OpPageTable:
		if bad := needs(step.From != "", "from is required: the alias of a page step"); bad != nil {
			return bad
		}
		if step.Ref == "" && step.Index < 0 {
			return stepError(index, step, "index cannot be negative")
		}
		return needs(len(step.Ref) <= 400, "ref is longer than 400 bytes")
	case OpPageFind:
		if bad := needs(step.From != "", "from is required: the alias of a page step"); bad != nil {
			return bad
		}
		return needs(strings.TrimSpace(step.Query) != "", "query is required")
	case OpPageFollow:
		if bad := needs(step.From != "", "from is required: the alias of a page step"); bad != nil {
			return bad
		}
		if step.Ref == "" && strings.TrimSpace(step.URL) == "" {
			return stepError(index, step, "ref or url is required; take a ref from page.links so the step follows a link that was actually observed")
		}
		return nil
	case OpLocator:
		if bad := needs(step.From != "", "from is required: the page or list to locate in"); bad != nil {
			return bad
		}
		switch step.Field {
		case "", "link", "table":
		default:
			return stepError(index, step, "field names what to locate: \"link\" or \"table\"; use filter to narrow by text")
		}
		return checkLimit(20)
	case OpDataFilter, OpDataSort, OpDataProject, OpDataTake, OpDataCount:
		if bad := needs(step.From != "", "from is required: the list to transform"); bad != nil {
			return bad
		}
		if step.Op == OpDataProject {
			if bad := needs(len(step.Fields) > 0, "fields is required: the keys to keep from each item"); bad != nil {
				return bad
			}
			if len(step.Fields) > 8 {
				return stepError(index, step, "fields may name at most 8 keys")
			}
		}
		if step.Op == OpDataFilter && strings.TrimSpace(step.Filter) == "" {
			return stepError(index, step, "filter is required: the substring each item must contain")
		}
		return checkLimit(limits.MaxLinks)
	case OpExport:
		if bad := needs(step.From != "", "from is required: what to export"); bad != nil {
			return bad
		}
		if bad := needs(strings.TrimSpace(step.Name) != "", "name is required: the workspace path to publish, for example exports/rows.csv"); bad != nil {
			return bad
		}
		return needs(len(step.Name) <= 200, "name is longer than 200 bytes")
	case OpWorkspaceRead:
		if bad := needs(strings.TrimSpace(step.Path) != "", "path is required"); bad != nil {
			return bad
		}
		return needs(len(step.Path) <= 200, "path is longer than 200 bytes")
	case OpWorkspaceList:
		return needs(len(step.Path) <= 200, "path is longer than 200 bytes")
	case OpStateSet:
		if bad := needs(strings.TrimSpace(step.Key) != "", "key is required"); bad != nil {
			return bad
		}
		return needs(len(step.Key) <= 48, "key may be at most 48 bytes")
	}
	return nil
}
