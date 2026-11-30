package webscript

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"chat-agent/internal/webtools"
)

// WebSource is the backend seam. Static HTTP (webtools.Client) implements it today;
// a browser worker has to implement the same three calls and return the same
// webtools.Failure values, so a caller cannot tell from the envelope which backend
// answered except by the `target` and `via` fields that are meant to say so.
//
// Everything a plan can reach goes through this interface. There is no other way out
// of the process: no socket is created here, no host path is opened for the plan, and
// no node, CDP or Playwright object exists to be reached.
type WebSource interface {
	Fetch(ctx context.Context, url string) (webtools.Page, error)
	Search(ctx context.Context, query string) ([]webtools.Result, error)
	SearchEnabled() bool
}

type browserSource interface {
	BrowserEnabled() bool
	FetchBrowser(context.Context, string) (webtools.Page, error)
	FetchStatic(context.Context, string) (webtools.Page, error)
}

func (e *Environment) browser() browserSource {
	backend, _ := e.Source.(browserSource)
	return backend
}

// Limits bound one call. They are values rather than constants so a test can shrink
// them, but the defaults are what a deployment gets and what the help text promises.
type Limits struct {
	MaxSteps        int
	MaxFetches      int
	MaxOutputBytes  int
	DefaultDeadline time.Duration
	MaxDeadline     time.Duration
	MaxStateBytes   int
	MaxExportBytes  int
	MaxContent      int
	MaxLinks        int
	MaxSearch       int
}

// DefaultLimits are deliberately small. A plan that needs more steps than this is
// usually a plan that should be several calls, which also means the model gets to
// look at what it has before spending more budget.
func DefaultLimits() Limits {
	return Limits{
		MaxSteps:        24,
		MaxFetches:      6,
		MaxOutputBytes:  16 << 10,
		DefaultDeadline: 30 * time.Second,
		MaxDeadline:     120 * time.Second,
		MaxStateBytes:   8 << 10,
		MaxExportBytes:  maxExportBytes,
		MaxContent:      6000,
		MaxLinks:        40,
		MaxSearch:       8,
	}
}

func (l Limits) withDefaults() Limits {
	defaults := DefaultLimits()
	if l.MaxSteps <= 0 {
		l.MaxSteps = defaults.MaxSteps
	}
	if l.MaxFetches <= 0 {
		l.MaxFetches = defaults.MaxFetches
	}
	if l.MaxOutputBytes <= 0 {
		l.MaxOutputBytes = defaults.MaxOutputBytes
	}
	if l.DefaultDeadline <= 0 {
		l.DefaultDeadline = defaults.DefaultDeadline
	}
	if l.MaxDeadline <= 0 {
		l.MaxDeadline = defaults.MaxDeadline
	}
	if l.MaxStateBytes <= 0 {
		l.MaxStateBytes = defaults.MaxStateBytes
	}
	if l.MaxExportBytes <= 0 {
		l.MaxExportBytes = defaults.MaxExportBytes
	}
	if l.MaxContent <= 0 {
		l.MaxContent = defaults.MaxContent
	}
	if l.MaxLinks <= 0 {
		l.MaxLinks = defaults.MaxLinks
	}
	if l.MaxSearch <= 0 {
		l.MaxSearch = defaults.MaxSearch
	}
	return l
}

// Runtime is what has to outlive one call: the conversation's page handles and the
// runs in flight. It is process-lifetime state keyed by conversation; nothing in it
// is a capability, and nothing in it survives a restart on purpose.
type Runtime struct {
	pages         *webtools.ObservationStore
	ops           *operationStore
	now           func() time.Time
	downloadSlots chan struct{}
}

func NewRuntime() *Runtime {
	now := time.Now
	return &Runtime{pages: new(webtools.ObservationStore), ops: newOperationStore(now), now: now, downloadSlots: make(chan struct{}, 2)}
}

func NewPersistentRuntime(receipts string) *Runtime {
	runtime := NewRuntime()
	runtime.ops.receipts = receipts
	return runtime
}

// Close joins operations before the owning plugin closes its workspace.
func (r *Runtime) Close() {
	if r != nil {
		r.ops.close()
	}
}

var (
	sharedOnce sync.Once
	shared     *Runtime
)

// Shared is the runtime the registered tool uses. Tests build their own with
// NewRuntime so one test cannot see another's pages or operations.
func Shared() *Runtime {
	sharedOnce.Do(func() { shared = NewRuntime() })
	return shared
}

// Environment is one call's view of the host: where pages come from, where exports
// go, whose conversation this is, and what it may spend.
type Environment struct {
	Runtime         *Runtime
	Source          WebSource
	Files           *WorkspaceFS
	Pages           *webtools.ObservationStore
	ExecutionTarget string
	// Session scopes page handles and operations to one conversation.
	Session string
	// HostOperationID is the harness's durable identity for this tool call. When it
	// is present the envelope carries it, so the outcome can be reconciled against
	// the recorded operation instead of an id this package invented.
	HostOperationID string
	Limits          Limits
	Now             func() time.Time
}

func (e *Environment) limits() Limits { return e.Limits.withDefaults() }

func (e *Environment) runtime() *Runtime {
	if e.Runtime != nil {
		return e.Runtime
	}
	return Shared()
}

func (e *Environment) pages() *webtools.ObservationStore {
	if e.Pages != nil {
		return e.Pages
	}
	return e.runtime().pages
}

func (e *Environment) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// Run answers one call. The error return is only for a request that could not be
// understood at all; everything a plan can hit becomes an envelope with ok=false and
// a coded failure, because the caller needs the stage and the retryable flag and a
// flattened sentence cannot carry them.
func (e *Environment) Run(ctx context.Context, request Request) (Envelope, error) {
	limits := e.limits()
	switch request.Action {
	case ActionHelp:
		return e.answerHelp(request, limits), nil
	case ActionStatus:
		return e.answerStatus(request), nil
	case ActionCancel:
		return e.answerCancel(request), nil
	}
	return e.runPlan(ctx, request, limits)
}

// runPlan validates the plan, registers the operation, and then either runs the plan
// in this call or hands it to a detached goroutine when the caller asked for a job.
func (e *Environment) runPlan(ctx context.Context, request Request, limits Limits) (Envelope, error) {
	browser := e.browser()
	if request.Target == TargetBrowser && (browser == nil || !browser.BrowserEnabled()) {
		return e.refuse(TargetBrowser, &Failure{
			Stage:   StageBackend,
			Code:    CodeBrowserUnavailable,
			Message: "this host has no browser backend: only static HTTP pages can be read here. Report the limit instead of retrying, or use page.open on a server-rendered address",
		}), nil
	}
	if bad := validatePlan(request.Steps, limits); bad != nil {
		return e.refuse(request.Target, bad), nil
	}
	if len(request.State) > 0 {
		if bad := checkState(request.State, limits.MaxStateBytes); bad != nil {
			return e.refuse(request.Target, bad), nil
		}
	}
	runtime := e.runtime()
	digest := request.digest()
	operationID := request.OperationID
	if operationID == "" {
		operationID = e.HostOperationID
	}
	if operationID == "" {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			return Envelope{}, errors.New("could not allocate an operation id")
		}
		operationID = "ws_" + hex.EncodeToString(random[:])
	}
	lookupOnly := request.OperationID != "" && e.HostOperationID != "" && request.OperationID != e.HostOperationID
	existing, created, err := runtime.ops.create(operationID, e.Session, digest, len(request.Steps), lookupOnly)
	if err != nil {
		out := e.refuse(request.Target, failure(StageOperation, CodeOutcomeUnknown, "could not verify or save the web operation receipt"))
		out.OperationID = operationID
		return out, nil
	}
	if !created {
		if existing == nil {
			if lookupOnly {
				return e.refuse(request.Target, failure(StageOperation, CodeOperationUnknown, "original operation is unavailable; check the host record before submitting new work")), nil
			}
			return e.refuse(request.Target, failure(StageBudget, CodeBudgetExhausted, "web operation capacity reached or service stopping")), nil
		}
		// An id that is already known is not a new run, whatever the caller meant. If
		// the plan matches, this is the same operation: answer with its state instead of
		// doing the work twice, which is the difference between a reconnect and a
		// repeated side effect.
		if existing.session != e.Session {
			out := e.refuse(request.Target, &Failure{
				Stage:   StageOperation,
				Code:    CodeOperationUnknown,
				Message: "that operation id belongs to another conversation",
			})
			out.OperationID = operationID
			return out, nil
		}
		if existing.digest != digest {
			out := e.refuse(request.Target, &Failure{
				Stage:   StageOperation,
				Code:    CodeOperationConflict,
				Message: fmt.Sprintf("operation %s already exists with a different plan; use a new operation_id or check the old one with action=status", operationID),
			})
			out.OperationID = operationID
			return out, nil
		}
		if existing.status == StatusRunning {
			out := existing.view(false)
			out.Action, out.Untrusted = ActionRun, true
			return out, nil
		}
		out := existing.view(true)
		if existing.status != StatusOutcomeUnknown {
			out.Next = "this operation already finished; its result is repeated here. Do not run the same plan again on the strength of a disconnect alone."
		}
		return out, nil
	}

	if !request.Background {
		// The foreground run is cancellable too: a caller that notices the call is
		// taking too long can reach it through action=cancel, and a turn interrupt
		// still reaches it through the request context.
		runCtx, cancel := context.WithCancel(ctx)
		runtime.ops.setCancel(operationID, cancel)
		envelope := e.execute(runCtx, request, operationID, limits)
		cancel()
		// The terminal reply is kept even though this call already returns it: a
		// caller that loses the reply (a dropped connection, a restart of the client)
		// can ask action=status for the same envelope instead of running the plan again.
		runtime.ops.finish(operationID, &envelope)
		return envelope, nil
	}

	// A background run is a job: this call returns the identity immediately and the
	// caller polls action=status. The run is detached from the request context so a
	// dropped connection does not kill work that is already in flight, but it keeps
	// its own deadline and its own cancellable context, which is what action=cancel
	// reaches.
	detached, cancel := context.WithCancel(context.WithoutCancel(ctx))
	runtime.ops.setCancel(operationID, cancel)
	go func() {
		defer cancel()
		envelope := e.execute(detached, request, operationID, limits)
		runtime.ops.finish(operationID, &envelope)
	}()
	out := newEnvelope(ActionRun, request.Target)
	out.OK = true
	out.Status = StatusRunning
	out.OperationID = operationID
	out.Budget = &Budget{StepsLimit: len(request.Steps), FetchesLimit: limits.MaxFetches, DeadlineMS: int64(deadlineFor(request, limits, true).Milliseconds())}
	out.Pages = &PagesView{Kept: e.pages().Count(e.Session), Limit: webtools.MaxObservationsPerSession}
	out.Next = "this plan is running in the background; call web_script with action=status and this operation_id. Do not start it again while it is running, and do not assume it succeeded."
	return out, nil
}

// execute runs the plan and returns the reply. It never returns an error for a plan
// failure: those are envelopes. The error return exists for the one case the reply
// cannot express, which is this package itself failing to build one.
func (e *Environment) execute(ctx context.Context, request Request, operationID string, limits Limits) Envelope {
	started := e.now()
	deadline := deadlineFor(request, limits, request.Background)
	runCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	call := &runner{
		env:             e,
		ctx:             runCtx,
		limits:          limits,
		requestedTarget: request.Target,
		envelope: Envelope{
			Protocol: Protocol, Untrusted: true, Action: ActionRun,
			OperationID: operationID, Target: effectiveTarget(request.Target),
			Results: map[string]any{}, State: request.State,
		},
		aliases: map[string]*value{},
	}
	envelope := call.run(request)
	envelope.Budget = &Budget{
		StepsUsed: call.stepsDone, StepsLimit: len(request.Steps),
		FetchesUsed: call.fetches, FetchesLimit: limits.MaxFetches,
		ElapsedMS: e.now().Sub(started).Milliseconds(), DeadlineMS: deadline.Milliseconds(),
	}
	envelope.Pages = &PagesView{Kept: e.pages().Count(e.Session), Limit: webtools.MaxObservationsPerSession}
	return envelope
}

func effectiveTarget(target string) string {
	switch target {
	case TargetBrowser:
		return TargetBrowser
	case TargetAuto:
		// Auto means "the best backend that exists"; today that is static HTTP, and
		// the envelope says static so nobody believes a browser rendered the page.
		return TargetStatic
	default:
		return TargetStatic
	}
}

// deadlineFor bounds one run. A foreground run is also bounded by the tool timeout
// the host applies, so the deadline here is the smaller of the two in practice; a
// background run has no tool timeout and therefore gets the longer default.
func deadlineFor(request Request, limits Limits, background bool) time.Duration {
	deadline := limits.DefaultDeadline
	if background {
		deadline = 60 * time.Second
	}
	if request.DeadlineSeconds > 0 {
		deadline = time.Duration(request.DeadlineSeconds) * time.Second
	}
	if deadline > limits.MaxDeadline {
		deadline = limits.MaxDeadline
	}
	return deadline
}

// refuse builds a failure envelope. It is used both before a plan starts and when the
// environment itself refused the call, and it never claims a page was observed.
func (e *Environment) refuse(target string, bad *Failure) Envelope {
	out := newEnvelope(ActionRun, effectiveTarget(target))
	out.OK = false
	out.Status = StatusFailed
	out.Failure = bad
	if bad != nil {
		if bad.Code == CodeOutcomeUnknown {
			out.Status = StatusOutcomeUnknown
		}
		out.Next = nextFor(bad)
	}
	return out
}

// nextFor turns a coded failure into the next move a caller can take. This is the
// "建议动作" column of the design document, kept next to the codes themselves so a
// new code cannot be added without an answer.
func nextFor(bad *Failure) string {
	switch bad.Code {
	case webtools.CodeNeedsRender, CodeBrowserUnavailable:
		return "the selected reader did not obtain dynamic text; report that limit, or try a server-rendered address for the same content"
	case webtools.CodePolicyDenied, webtools.CodePrivateDestination, webtools.CodeRedirectBlocked:
		return "the address is outside what this host may reach; do not look for another way around the boundary, explain it"
	case webtools.CodeRateLimited:
		return "the site asked for fewer requests; wait, or stop and report it. Do not retry in a loop"
	case webtools.CodeLoginRequired, webtools.CodeAccessDenied, webtools.CodeChallengeRequired:
		return "the site will not serve this to an automated reader; say so plainly instead of quoting it"
	case CodeStaleRef, CodeUnknownRef:
		return "observe the page again with page.links or page.table and use the references from that answer"
	case CodeBudgetExhausted:
		return "split the plan into smaller calls, or continue from the artifacts already exported"
	case CodeExportExists:
		return "choose another export name, or read the existing file first and pass expected_sha256 to replace it deliberately"
	case CodeOutcomeUnknown:
		return "query the old operation with action=status before doing anything else; do not run the plan again on a disconnect alone"
	case CodeOperationCancelled:
		return "the run was cancelled; the results and exports it already produced are kept"
	case CodeStateInvalid:
		return "keep state to a small JSON object; store bulky data in an export and keep only its path in state"
	}
	if bad.Retryable {
		return "the failure is retryable; retry once if it matters, otherwise report it"
	}
	return "report this failure with its code rather than working around it"
}

// checkState bounds the caller's JSON. State travels through the model transcript, so
// an unbounded blob is a way to spend context on data that belongs in an artifact.
func checkState(state map[string]any, limit int) *Failure {
	encoded, err := marshalState(state)
	if err != nil {
		return failure(StageScript, CodeStateInvalid, "state is not encodable as JSON")
	}
	if len(encoded) > limit {
		return &Failure{Stage: StageScript, Code: CodeStateInvalid, Message: fmt.Sprintf("state is %d bytes and the limit is %d; keep only the identifiers and cursors you need and put bulk data in an export", len(encoded), limit)}
	}
	return nil
}

// marshalState encodes state for its digest and its size check.
func marshalState(state map[string]any) ([]byte, error) {
	return json.Marshal(state)
}
