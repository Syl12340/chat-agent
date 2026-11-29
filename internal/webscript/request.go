package webscript

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"
)

// Protocol is the version tag carried in every envelope. A caller that stores a
// result can tell which contract produced it, which is what makes it possible to
// keep the v1 web_exec(url, command, mode) tool untouched next to this one instead
// of redefining a name that existing callers rely on.
const Protocol = "webscript/1"

// The action a call asks for. One entry point with four actions is deliberate: the
// design requirement is that a growing SDK must not become one tool per method.
const (
	ActionRun    = "run"
	ActionHelp   = "help"
	ActionStatus = "status"
	ActionCancel = "cancel"
)

// Targets name an execution backend. Only static HTTP exists today; the browser
// target is the reserved slot for the isolation work, and selecting it fails closed
// rather than silently downgrading, so a caller never believes it browsed.
const (
	TargetStatic  = "static"
	TargetAuto    = "auto"
	TargetBrowser = "browser"
)

// The terminal and in-flight states a run can be in.
const (
	StatusSucceeded = "succeeded"
	StatusPartial   = "partial"
	StatusFailed    = "failed"
	StatusRunning   = "running"
	StatusCancelled = "cancelled"
	// StatusOutcomeUnknown means the call ended before the plan did and this host
	// cannot claim what the far side did next. The caller must query the operation
	// instead of running the plan again.
	StatusOutcomeUnknown = "outcome_unknown"
)

// Request is one web_script call. Steps is the plan; State is the caller's own
// JSON, echoed back so a continuation does not have to remember it in prose.
type Request struct {
	Action          string         `json:"action"`
	Steps           []Step         `json:"steps"`
	State           map[string]any `json:"state"`
	OperationID     string         `json:"operation_id"`
	Background      bool           `json:"background"`
	DeadlineSeconds int            `json:"deadline_seconds"`
	Target          string         `json:"target"`
	Topic           string         `json:"topic"`
	ContinueOnError bool           `json:"continue_on_error"`
}

// ParseRequest decodes one call strictly. An unknown field is a mistake worth
// naming: the schema cannot describe a step's per-op fields, so a typo inside a
// step would otherwise be silently ignored and the step would run with a zero
// value.
func ParseRequest(raw json.RawMessage) (Request, error) {
	var request Request
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&request); err != nil {
		return Request{}, errors.New("invalid web_script arguments: " + err.Error())
	}
	if decoder.More() {
		return Request{}, errors.New("invalid web_script arguments: trailing data")
	}
	if request.Action == "" {
		request.Action = ActionRun
	}
	switch request.Action {
	case ActionRun, ActionHelp, ActionStatus, ActionCancel:
	default:
		return Request{}, fmt.Errorf("action must be run, help, status or cancel, not %q", request.Action)
	}
	if request.Target == "" {
		request.Target = TargetStatic
	}
	switch request.Target {
	case TargetStatic, TargetAuto, TargetBrowser:
	default:
		return Request{}, fmt.Errorf("target must be static, auto or browser, not %q", request.Target)
	}
	return request, nil
}

// digest identifies the program, not the data it ran with. Two calls that carry the
// same plan under the same operation id are the same operation; a different plan
// under a used id is a mistake that must not be replayed as if it were the original.
func (r Request) digest() string {
	plan, err := json.Marshal(struct {
		Steps  []Step `json:"steps"`
		Target string `json:"target"`
	}{r.Steps, r.Target})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(plan)
	return fmt.Sprintf("%x", sum[:])
}

// Budget is what the call consumed against its own limits. It is part of the
// envelope because a model that ran out of steps needs to know whether to continue
// in a second call or narrow the plan.
type Budget struct {
	StepsUsed    int   `json:"steps_used"`
	StepsLimit   int   `json:"steps_limit"`
	FetchesUsed  int   `json:"fetches_used"`
	FetchesLimit int   `json:"fetches_limit"`
	ElapsedMS    int64 `json:"elapsed_ms"`
	DeadlineMS   int64 `json:"deadline_ms"`
}

// Source is the provenance record for one observation. Static HTTP and a future
// browser worker both append these, so an exported file can always be traced to
// the addresses and revisions it was built from.
type Source struct {
	URL       string `json:"url"`
	Via       string `json:"via"`
	PageID    string `json:"page_id,omitempty"`
	Revision  int    `json:"revision,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Bytes     int    `json:"bytes,omitempty"`
	FetchedAt string `json:"fetched_at,omitempty"`
	Step      string `json:"step,omitempty"`
}

// Artifact is one file this call published into the approved workspace. It names a
// relative path and a digest, never a host path: the file is delivered to the user
// through workspace_share, not through the model transcript.
type Artifact struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Format  string `json:"format"`
	Bytes   int    `json:"bytes"`
	SHA256  string `json:"sha256"`
	Rows    int    `json:"rows,omitempty"`
	Created string `json:"created,omitempty"`
}

// PagesView reports how much of the conversation's page store is in use, so a model
// can see the budget it is spending before it loses the old handle.
type PagesView struct {
	Kept  int `json:"kept"`
	Limit int `json:"limit"`
}

// Help is the on-demand documentation payload. The resident prompt carries one
// short paragraph; everything else is fetched only when the model asks for it.
type Help struct {
	Topic    string   `json:"topic"`
	Text     string   `json:"text"`
	Ops      []string `json:"ops,omitempty"`
	Examples []string `json:"examples,omitempty"`
}

// Envelope is what one call returns. ok=false plus a coded Failure is the only way
// this tool reports failure once a plan has started: the caller needs the stage and
// the retryable flag, not one flattened sentence.
type Envelope struct {
	Protocol    string         `json:"protocol"`
	Untrusted   bool           `json:"untrusted"`
	Action      string         `json:"action"`
	OK          bool           `json:"ok"`
	Status      string         `json:"status"`
	OperationID string         `json:"operation_id,omitempty"`
	Target      string         `json:"target"`
	Replayed    bool           `json:"replayed,omitempty"`
	Topic       string         `json:"topic,omitempty"`
	Help        *Help          `json:"help,omitempty"`
	Results     map[string]any `json:"results,omitempty"`
	ResultOrder []string       `json:"result_order,omitempty"`
	Omitted     []string       `json:"omitted_results,omitempty"`
	// StepErrors names the steps that failed without pretending they produced a
	// result. With continue_on_error there can be several, and each one is reported
	// here instead of being folded into the one failure the envelope carries.
	StepErrors  map[string]*Failure `json:"step_errors,omitempty"`
	State       map[string]any      `json:"state,omitempty"`
	StateSHA256 string              `json:"state_sha256,omitempty"`
	Sources     []Source            `json:"sources,omitempty"`
	Artifacts   []Artifact          `json:"artifacts,omitempty"`
	Pages       *PagesView          `json:"page_store,omitempty"`
	Budget      *Budget             `json:"budget,omitempty"`
	Failure     *Failure            `json:"error,omitempty"`
	Next        string              `json:"next,omitempty"`
}

// Output renders the envelope for the model, bounded.
//
// The bound is applied by dropping whole results, largest first, rather than by
// cutting the encoded JSON: a truncated JSON document is not data the model can
// use, and silently losing the tail of a page is how a model ends up quoting half a
// table. A dropped result is replaced by an explanation and named in
// omitted_results, so the caller can export it or ask for a smaller slice.
func (e Envelope) Output(limit int) (string, error) {
	if limit <= 0 {
		limit = 16 << 10
	}
	trimmed := e
	if len(e.Results) > 0 {
		trimmed.Results = make(map[string]any, len(e.Results))
		for name, value := range e.Results {
			trimmed.Results[name] = value
		}
	}
	raw, err := json.Marshal(trimmed)
	if err != nil {
		return "", errors.New("web_script result was not encodable")
	}
	for len(raw) > limit && len(trimmed.Results) > 0 {
		largest, size := "", -1
		for name, value := range trimmed.Results {
			encoded, marshalErr := json.Marshal(value)
			if marshalErr != nil {
				continue
			}
			if len(encoded) > size {
				largest, size = name, len(encoded)
			}
		}
		if largest == "" {
			break
		}
		delete(trimmed.Results, largest)
		trimmed.Omitted = append(trimmed.Omitted, largest)
		raw, err = json.Marshal(trimmed)
		if err != nil {
			return "", errors.New("web_script result was not encodable")
		}
	}
	if len(raw) > limit {
		// Last resort: the envelope itself is too big even with no results, which can
		// only come from a very large state or source list.
		trimmed.Sources = nil
		trimmed.State = nil
		trimmed.Next = "the result was larger than this tool can return; export it with artifacts.export or request a smaller slice"
		raw, err = json.Marshal(trimmed)
		if err != nil {
			return "", errors.New("web_script result was not encodable")
		}
	}
	if len(raw) > limit {
		return "", errors.New("web_script result exceeded the output budget even after trimming")
	}
	return string(raw), nil
}

// stateDigest lets a continuation notice whether the state it got back is the one
// it sent. It is a checksum, not a signature: it prevents confusion, not forgery.
func stateDigest(state map[string]any) string {
	if len(state) == 0 {
		return ""
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum[:])
}

// newEnvelope starts a run reply with the facts that hold for every call.
func newEnvelope(action, target string) Envelope {
	return Envelope{Protocol: Protocol, Untrusted: true, Action: action, Target: target}
}

// validAlias bounds a plan-local name. Aliases are only ever compared with the ones
// this package produced, so the rule is about keeping the envelope readable.
func validAlias(name string) bool {
	if len(name) == 0 || len(name) > 24 {
		return false
	}
	for index, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9' && index > 0, r == '_' && index > 0:
		default:
			return false
		}
	}
	return true
}

// clip bounds one field without splitting a rune. Dropping back to a valid string
// is the only correct cut: slicing at a byte offset can land inside a multi-byte
// character, and the replacement rune would change what the page said.
func clip(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	value = value[:limit]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

// isRuneStart reports a byte that begins a UTF-8 sequence.
func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
