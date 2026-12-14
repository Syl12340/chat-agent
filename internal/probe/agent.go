// Package probe implements chat-agent's minimal runtime with the Go standard library.
package probe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"chat-agent/internal/media"
	"chat-agent/plugins/builtin/clock"
)

const AgentID = "chat"

type Config struct {
	// ContinuousRun applies Timeout to each model step instead of the whole task.
	ContinuousRun bool
	// ParkReceipt lends the model slot to another session while the host
	// observes a known, read-only receipt. It returns with the slot reacquired.
	ParkReceipt func(context.Context, Checkpoint, func(context.Context) error) error
	// PreserveHistory prevents pre-turn compaction while a graded answer
	// references a previously verified assistant message.
	PreserveHistory bool
	PinnedMessages  map[string]bool
	// ReplyOnly preserves the transcript without replaying operations during regeneration.
	ReplyOnly bool
	// CheckRun revalidates revocable channel bindings at dispatch boundaries.
	CheckRun func() error
	// RequeueSupplement returns an unconsumed correction to its durable queue.
	RequeueSupplement      func(requestID string) error
	BaseURL, APIKey, Model string
	// UtilityModel handles background work that never faces the user: history
	// summaries. Empty means Model. Compaction is the one place a cheaper model
	// is safe, because its output is validated and rejected on failure.
	UtilityModel string
	// Zero turn/tool limits keep stepping until a final model response, cancel or
	// timeout. A positive value is an operator-imposed hard ceiling. Output zero
	// omits the provider parameter instead of inventing a default.
	MaxTurns, MaxToolCalls, MaxOutputTokens int
	Timeout                                 time.Duration
	TokenParameter                          string
	// ResponseFormat asks the provider to constrain decoding to a schema instead of
	// hoping the prompt was followed. It is a raw OpenAI-style response_format
	// object, so a caller opts in per run rather than globally: a model that does not
	// support constrained decoding must still work for everything else.
	ResponseFormat json.RawMessage
	Demo           bool
	// Proactive marks a turn this host started: a care follow-up, a topic share, a
	// reminder. It reaches tool availability so an unattended turn is not offered a
	// shell, and so conditions can tell "the person asked" from "we spoke first".
	Proactive                           bool
	UntrustedInput                      bool
	SystemPrompt, HostPrompt, Reference string
	Tools                               []Tool
	DisableBuiltinClock                 bool
	RoleID, SessionID                   string
	PrepareStep                         func(context.Context, StepContext) (StepState, error)
	Guards                              []ToolGuard
	// DecisionGate is the mandatory checkpoint for tools that declare a
	// decision requirement. Nil means no gating, which is correct when no tool
	// asks for it.
	DecisionGate DecisionGate
	// Approvals holds host-issued single-use authorizations for calls that were
	// refused only because no verdict could be obtained. Nil authorizes nothing.
	Approvals                     *ApprovalStore
	InteractiveApproval           bool
	Provider                      ModelProvider
	ModelRetries                  int
	FallbackModel                 string
	ContextBytes, KeepRecentTurns int
	HistoryFloor                  int
	Thinking, ReasoningEffort     string
	ResolveImage                  func(context.Context, media.Image) (string, error)
	RequestID                     string
	Recorder                      RunRecorder
	ResumePlan                    string
}

func DefaultConfig() Config {
	// A zero turn/tool budget means the harness keeps stepping until the model
	// returns a final response. Cancellation, the run timeout, per-tool timeouts,
	// approval gates and repeated-call detection remain the safety boundaries.
	return Config{Timeout: 5 * time.Minute, TokenParameter: "max_tokens", ContextBytes: 64 << 10, KeepRecentTurns: 4}
}

type toolCallKey struct{}
type toolSessionKey struct{}
type toolRoleKey struct{}
type toolInputsKey struct{}
type externalContentKey struct{}

// ToolExternalContent lets a tool with both read and write actions enforce the
// same external-content policy on the specific action that will run.
func ToolExternalContent(ctx context.Context) bool {
	external, _ := ctx.Value(externalContentKey{}).(bool)
	return external
}

// ToolContext attaches the trusted per-call values a tool may read: which
// conversation, which role, which call and which idempotent operation. The
// executor calls it once, immediately before dispatch.
//
// It is exported as the single definition of that context so a plugin test can
// build exactly what the harness builds, instead of standing up a model to reach
// the same state. Nothing else should call it.
func ToolContext(ctx context.Context, sessionID, roleID, callID, operationID string) context.Context {
	ctx = context.WithValue(ctx, toolCallKey{}, callID)
	ctx = context.WithValue(ctx, toolSessionKey{}, sessionID)
	ctx = context.WithValue(ctx, toolRoleKey{}, roleID)
	if operationID != "" {
		ctx = context.WithValue(ctx, toolOperationKey{}, operationID)
	}
	return ctx
}

// ToolInputs returns the user messages that started this run, in order.
//
// It is the only trusted source for a write tool's provenance check. Assistant
// output, tool results and earlier history are all excluded, so a fabricated
// quote cannot be laundered through a previous reply and then cited as consent.
// The returned slice is read-only; a caller must not modify it.
func ToolInputs(ctx context.Context) []string {
	messages, _ := ctx.Value(toolInputsKey{}).([]Message)
	texts := make([]string, 0, len(messages))
	for _, message := range messages {
		texts = append(texts, message.Content)
	}
	return texts
}

func ToolEvidenceMessageID(ctx context.Context, quote string) string {
	messages, _ := ctx.Value(toolInputsKey{}).([]Message)
	for _, message := range messages {
		if message.ID != "" && TurnHasEvidence([]string{message.Content}, quote) {
			return message.ID
		}
	}
	return ""
}

// WithToolInputs adds this turn's user text. The run wraps its context once
// before the first model call, so every tool call in the turn sees the same
// inputs and a retry cannot widen them.
func WithToolInputs(ctx context.Context, inputs []Message) context.Context {
	messages := make([]Message, 0, len(inputs))
	for _, input := range inputs {
		if input.Role == "user" && input.Content != "" {
			messages = append(messages, Message{ID: input.ID, Content: input.Content})
		}
	}
	return context.WithValue(ctx, toolInputsKey{}, messages)
}

// ToolCallID lets a tool scope an idempotency key to the current invocation.
func ToolCallID(ctx context.Context) string { id, _ := ctx.Value(toolCallKey{}).(string); return id }

// ToolSessionID exposes only the already-authorized opaque conversation scope
// to a tool. It is useful for issuing a same-session download receipt and does
// not grant access to the session store.
func ToolSessionID(ctx context.Context) string {
	id, _ := ctx.Value(toolSessionKey{}).(string)
	return id
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}
type Message struct {
	// ID is a host-owned durable identity. It is persisted in history and shown
	// to authenticated clients, but modelVisibleMessages always removes it.
	ID string `json:"id,omitempty"`
	// Source is host-only provenance for ephemeral request context.
	Source string `json:"source,omitempty"`
	// Origin marks a persisted message the user did not ask for, so the client can
	// present it differently from a reply. Empty for ordinary turns, "proactive"
	// for messages the assistant started on its own. It is persisted and shown to
	// clients, and removed for the model just like ID.
	Origin           string        `json:"origin,omitempty"`
	Role             string        `json:"role"`
	Content          string        `json:"content"`
	ToolCalls        []ToolCall    `json:"tool_calls,omitempty"`
	ToolCallID       string        `json:"tool_call_id,omitempty"`
	Images           []media.Image `json:"images,omitempty"`
	ReasoningContent string        `json:"reasoning_content,omitempty"`
	// Interrupted marks a message that was delivered before its turn stopped. The
	// text is what the person actually read, kept so the transcript does not lose an
	// answer that was already on screen; the model also needs it, or the next turn
	// continues from a history where it never spoke.
	//
	// It is additive: readers that do not know the field simply see an ordinary
	// assistant message, and no session format version has to move for it.
	Interrupted bool `json:"interrupted,omitempty"`
}
type EventType string

const (
	EventTextDelta       EventType = "text_delta"
	EventToolCallStart   EventType = "tool_start"
	EventToolResult      EventType = "tool_result"
	EventToolOutputDelta EventType = "tool_output_delta"
	EventCheckpoint      EventType = "checkpoint"
	EventRunState        EventType = "run_state"
	EventDone            EventType = "done"
	EventError           EventType = "error"
	EventCompactionStart EventType = "compaction_start"
	EventCompactionDone  EventType = "compaction_done"
	EventThinking        EventType = "thinking"
	EventReasoningDelta  EventType = "reasoning_delta"
	// EventUsage reports what one model call cost. A turn with tool calls has
	// several, so a listener must accumulate rather than overwrite.
	EventUsage EventType = "usage"
)

type ToolResult struct {
	Output     string           `json:"output"`
	Error      string           `json:"error,omitempty"`
	Value      json.RawMessage  `json:"value,omitempty"`
	Code       string           `json:"code,omitempty"`
	CallID     string           `json:"call_id,omitempty"`
	DurationMS int64            `json:"duration_ms,omitempty"`
	Truncated  bool             `json:"truncated,omitempty"`
	Receipt    *BusinessReceipt `json:"receipt,omitempty"`
	// Decision is the gate trace: what was asked, what came back, and why the call
	// was allowed or refused. Absent when the tool needs no evaluation.
	Decision  *DecisionRecord `json:"decision,omitempty"`
	outputRef string
}
type Event struct {
	Type       EventType
	Text       string
	ToolCall   *ToolCall
	ToolView   *ToolView
	Result     *ToolResult
	ToolOutput *ToolOutputDelta
	RunState   *Checkpoint
	// Usage carries what one model call cost, reported once that call ends. It rides
	// the event stream rather than the reply so a caller can show cost before the
	// turn is finished, and so a mid-turn failure still accounts for what was spent.
	Usage *Usage
	// Timing rides with Usage: throughput needs the gap between the first token and
	// the last, which only the call itself can measure.
	Timing *CallTiming
	// Model names the route that actually served this call. It rides with Usage
	// because a step that failed over to the fallback model is billed by that
	// model, not by the one the person picked - and a total attributed to the
	// wrong model answers no question anyone asked.
	Model        string
	Step         int
	HistoryIndex int
	TaskPlan     string
	Error        error
}
type Agent struct {
	config    Config
	session   *Session
	registry  *ToolRegistry
	executor  ToolExecutor
	provider  ModelProvider
	turnStart int
	taskPlan  string
	// supplements are corrections that arrived while this turn was already
	// running. They live here rather than on the session because the turn holds
	// the session lock for its entire duration - appending to the transcript
	// mid-turn deadlocks the writer against itself.
	supplementMu      sync.Mutex
	supplementsClosed bool
	supplements       []pendingSupplement
	// usedMu guards usedTools, which the step's availability conditions read while
	// the same turn may still be recording a tool it just ran.
	usedMu         sync.Mutex
	usedTools      []string
	requestedTools []string
	// turnHasURL records that the person supplied an address this turn. It is set
	// once when the turn starts and read by every step of it.
	turnHasURL bool
	recentWeb  bool
}

// noteUsedTool records one call for the rest of the turn.
func (a *Agent) noteUsedTool(name string) {
	a.usedMu.Lock()
	defer a.usedMu.Unlock()
	for _, seen := range a.usedTools {
		if seen == name {
			return
		}
	}
	a.usedTools = append(a.usedTools, name)
}

// usedToolNames copies the turn's calls for a step context.
func (a *Agent) usedToolNames() []string {
	a.usedMu.Lock()
	defer a.usedMu.Unlock()
	return append([]string(nil), a.usedTools...)
}

// pendingSupplement is a correction waiting for a legal point in the transcript.
// The request id is the durable identity the queue already assigned, so the host
// can tell a retry of the same words from a second instruction.
type pendingSupplement struct {
	requestID string
	content   string
}

// AddSupplement records a correction for the turn that is currently running. The
// next assembly writes it into the transcript as a real user message, so it has a
// durable id, reaches every later model step, and is still there after a restart.
// Returns false when the turn cannot take more.
func (a *Agent) AddSupplement(requestID, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 8<<10 {
		return false
	}
	a.supplementMu.Lock()
	defer a.supplementMu.Unlock()
	if a.supplementsClosed || len(a.supplements) >= 4 {
		return false
	}
	a.supplements = append(a.supplements, pendingSupplement{requestID: requestID, content: text})
	return true
}

// takeSupplements hands out queued corrections, but only when the transcript ends
// on something a user message may legally follow. Placing one after an assistant
// tool call would separate that call from its results.
func (a *Agent) takeSupplements(last Message) []pendingSupplement {
	a.supplementMu.Lock()
	defer a.supplementMu.Unlock()
	if len(a.supplements) == 0 {
		return nil
	}
	if last.Role == "assistant" && len(last.ToolCalls) > 0 {
		return nil
	}
	out := a.supplements
	a.supplements = nil
	return out
}

// supplementOrigin marks a persisted message the user added to a turn that was
// already running. The client shows it differently from the opening request and
// the model still sees the words as the user's own.
const supplementOrigin = "supplement"

// SupplementMessageID joins the durable request to its transcript entry
// without treating two identical corrections as retries.
func SupplementMessageID(sessionID, requestID string) string {
	digest := sha256.Sum256([]byte("ca/supplement/v1\x00" + sessionID + "\x00" + requestID))
	return fmt.Sprintf("msg_%x", digest[:16])
}

// applySupplements writes corrections into the transcript. The caller holds the
// session lock for the whole turn, which is exactly why this must happen here: the
// request handler cannot append, and a correction that exists only inside one model
// request would be lost by the next step or the next restart.
func (a *Agent) applySupplements(items []pendingSupplement) error {
	messages := make([]Message, 0, len(items))
	for _, item := range items {
		messages = append(messages, Message{ID: SupplementMessageID(a.config.SessionID, item.requestID), Role: "user", Content: item.content, Origin: supplementOrigin})
	}
	if err := a.session.append(messages...); err != nil {
		if a.config.RequeueSupplement != nil {
			for _, item := range items {
				err = errors.Join(err, a.config.RequeueSupplement(item.requestID))
			}
		}
		return err
	}
	return nil
}

// FlushSupplements writes a correction still waiting into the transcript when the
// turn ends without reaching a step that would apply it.
//
// The words are already durable in the turn record, so nothing is lost either way.
// What the transcript adds is that the model knows they were said: without it the
// next turn continues from a conversation where the person never sent that message,
// while the turn list shows they did.
func (a *Agent) FlushSupplements() error {
	a.supplementMu.Lock()
	a.supplementsClosed = true
	items := a.supplements
	a.supplements = nil
	a.supplementMu.Unlock()
	if len(items) == 0 {
		return nil
	}
	if a.config.RequeueSupplement != nil {
		var result error
		for _, item := range items {
			result = errors.Join(result, a.config.RequeueSupplement(item.requestID))
		}
		return result
	}
	// A user message may not follow a tool call that has no results yet: it would
	// separate the call from its results and every later request would be malformed.
	// The turn record still holds the text, so refusing here loses nothing.
	if messages := a.session.Messages(); len(messages) > 0 {
		if last := messages[len(messages)-1]; last.Role == "assistant" && len(last.ToolCalls) > 0 {
			return nil
		}
	}
	return a.applySupplements(items)
}

func New(c Config, sess *Session) (*Agent, error) {
	if !c.Demo && c.Provider == nil {
		u, err := url.Parse(c.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("base URL must be HTTP(S) without credentials, query or fragment")
		}
	}
	if (!c.Demo && (strings.TrimSpace(c.Model) == "" || (c.Provider == nil && c.APIKey == ""))) || sess == nil {
		return nil, errors.New("API key, model and session are required")
	}
	if c.MaxTurns < 0 || c.MaxToolCalls < 0 || c.MaxOutputTokens < 0 || c.Timeout <= 0 || len(c.HostPrompt) > 16<<10 {
		return nil, errors.New("turn, tool and output limits cannot be negative; timeout must be positive")
	}
	if c.ContextBytes < 0 || c.KeepRecentTurns < 0 {
		return nil, errors.New("context budget and preserved turns cannot be negative")
	}
	if c.TokenParameter != "max_tokens" && c.TokenParameter != "max_completion_tokens" {
		return nil, errors.New("token parameter must be max_tokens or max_completion_tokens")
	}
	if c.Thinking != "" && c.Thinking != "enabled" && c.Thinking != "disabled" {
		return nil, errors.New("invalid thinking setting")
	}
	if c.ReasoningEffort != "" && (c.Thinking != "enabled" || !validEffort(c.ReasoningEffort)) {
		return nil, errors.New("invalid reasoning effort")
	}
	tools := c.Tools
	if !c.DisableBuiltinClock {
		definition := clock.Tool()
		tools = append([]Tool{{Name: definition.Name, Order: definition.Order, Usage: definition.Usage, Description: definition.Description, Parameters: definition.Parameters, Execute: func(ctx context.Context, input json.RawMessage) (ToolResult, error) {
			result, err := definition.Handler(ctx, input)
			return ToolResult{Output: result.Output}, err
		}}}, tools...)
	}
	a := &Agent{config: c, session: sess, taskPlan: c.ResumePlan}
	if c.UtilityModel != "" && !c.Demo && !c.Proactive {
		for _, tool := range tools {
			if tool.Name == "local_workspace" || tool.Name == "workspace_batch_inspect" {
				tools = append(append([]Tool(nil), tools...), a.investigationTool())
				break
			}
		}
	}
	if c.Recorder != nil {
		tools = append(append([]Tool(nil), tools...), a.taskPlanTool())
	}
	if reader, ok := c.Recorder.(ToolOutputReader); ok {
		tools = append(append([]Tool(nil), tools...), outputTool(reader))
	}
	registry, err := NewToolRegistry(tools)
	if err != nil {
		return nil, err
	}
	provider := c.Provider
	if provider == nil {
		provider = &ChatCompletionsProvider{endpoint: strings.TrimRight(c.BaseURL, "/") + "/chat/completions", key: c.APIKey, client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	}
	a.registry, a.provider = registry, provider
	a.executor = ToolExecutor{guards: append([]ToolGuard(nil), c.Guards...), gate: c.DecisionGate, approvals: c.Approvals}
	return a, nil
}

// Run is synchronous; the response body is closed before returning. Callbacks
// must return promptly. One session admits only one run at a time.
func Run(ctx context.Context, a *Agent, timeout time.Duration, prompt string, emit func(Event)) error {
	return RunMessages(ctx, a, timeout, []Message{{Role: "user", Content: prompt}}, emit)
}

// RunMessages preserves individual user message boundaries in a merged turn.
func RunMessages(ctx context.Context, a *Agent, timeout time.Duration, inputs []Message, emit func(Event)) (runErr error) {
	if timeout <= 0 || len(inputs) == 0 || len(inputs) > 8 {
		return errors.New("invalid user message batch")
	}
	size, imageCount := 0, 0
	for _, input := range inputs {
		if input.Role != "user" || input.Source != "" || strings.TrimSpace(input.Content) == "" && len(input.Images) == 0 || len(input.ToolCalls) > 0 || input.ToolCallID != "" || input.ReasoningContent != "" {
			return errors.New("invalid user message")
		}
		if err := validateImages(input.Images); err != nil {
			return err
		}
		imageCount += len(input.Images)
		size += len(input.Content)
	}
	if size > 64<<10 || imageCount > 3 {
		return errors.New("prompt exceeds 64 KiB limit")
	}
	// Decided once, from what the person actually wrote, and held for the whole turn
	// so a tool does not appear on step one and vanish on step three.
	a.turnHasURL = mentionsURL(inputs)
	if !a.session.mu.TryLock() {
		return errors.New("session is busy")
	}
	defer a.session.mu.Unlock()
	a.supplementMu.Lock()
	a.supplementsClosed = false
	a.supplementMu.Unlock()
	// A correction the turn never reached is written here, while this call still owns
	// the session. The worker used to flush it after RunMessages returned, which is
	// after the unlock above: appending there ran outside the writer's mutual
	// exclusion, on a path that documents itself as holding the lock.
	defer func() {
		if flushErr := a.FlushSupplements(); flushErr != nil {
			runErr = errors.Join(runErr, flushErr)
		}
	}()
	if a.session.closed {
		return errors.New("session is closed")
	}
	if timeout > a.config.Timeout {
		timeout = a.config.Timeout
	}
	var cancel context.CancelFunc
	if a.config.ContinuousRun {
		ctx, cancel = context.WithCancel(ctx)
	} else {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	send := func(e Event) {
		if emit != nil {
			emit(e)
		}
	}
	state := func(value Checkpoint) {
		value.HistoryIndex = len(a.session.Messages())
		send(Event{Type: EventRunState, RunState: &value})
	}
	defer func() {
		if ctx.Err() != nil {
			runErr = errors.Join(context.Cause(ctx), runErr)
		}
		if runErr != nil {
			send(Event{Type: EventError, Error: runErr})
		} else {
			state(Checkpoint{State: CheckpointSettled})
			send(Event{Type: EventDone})
		}
	}()
	if a.config.Recorder != nil {
		if err := a.config.Recorder.AttemptStarted(ctx, AttemptRecord{SessionID: a.config.SessionID, RoleID: a.config.RoleID, RequestID: a.config.RequestID, HistoryFrom: len(a.session.Messages()), Inputs: cloneMessages(inputs), MaxTurns: a.config.MaxTurns, MaxTools: a.config.MaxToolCalls}); err != nil {
			return recordingError("attempt start", err)
		}
		defer func() {
			status, reason := "completed", "final_response"
			if runErr != nil {
				status, reason = "failed", "runtime_error"
			}
			if ctx.Err() != nil || errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
				status, reason = "canceled", "context_canceled"
			}
			finish := AttemptFinish{Status: status, StopReason: reason}
			if runErr != nil {
				finish.Error = runErr.Error()
			}
			if err := a.config.Recorder.AttemptFinished(context.WithoutCancel(ctx), finish); err != nil {
				runErr = errors.Join(runErr, recordingError("attempt finish", err))
			}
		}()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	prior := a.session.Messages()
	a.usedMu.Lock()
	a.requestedTools = nil
	a.usedMu.Unlock()
	a.turnStart = len(prior)
	a.recentWeb = hasRecentWebResult(prior[max(0, len(prior)-24):])
	externalInput := a.config.UntrustedInput
	for _, input := range inputs {
		externalInput = externalInput || len(input.Images) > 0
	}
	if a.config.ContextBytes > 0 && !a.config.PreserveHistory {
		// Size the same message projection a provider receives. Display-only
		// final reasoning remains in the journal but must not force an early
		// summary when it is not sent back to the model.
		data, _ := json.Marshal(modelVisibleMessages(append(a.session.ContextMessagesFrom(a.config.HistoryFloor), inputs...)))
		if len(data) > a.config.ContextBytes {
			state(Checkpoint{State: CheckpointCompact})
			send(Event{Type: EventCompactionStart})
			changed, err := a.compactLocked(ctx, inputs)
			if err != nil {
				return err
			}
			text := ""
			if !changed {
				text = "skipped"
			}
			send(Event{Type: EventCompactionDone, Text: text})
		}
	}
	if a.config.CheckRun != nil {
		if err := a.config.CheckRun(); err != nil {
			return err
		}
	}
	if err := a.session.append(inputs...); err != nil {
		return err
	}
	toolCtx := context.WithValue(WithToolInputs(ctx, inputs), toolOutputSinkKey{}, send)
	calls := 0
	var lastBatch [32]byte
	lastResults := []ToolResult{}
	lastFailures := map[string]bool{}
	var repetition repetitionHistory
	var pendingReceipts receiptGroup
	var receiptChange *ReceiptCursor
	wake := func() bool {
		a.supplementMu.Lock()
		defer a.supplementMu.Unlock()
		return len(a.supplements) != 0
	}
	forceFinal := a.config.ReplyOnly
	for turn := 0; ; turn++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.config.MaxTurns > 0 && turn >= a.config.MaxTurns {
			return fmt.Errorf("agent exceeded configured maximum turns (%d)", a.config.MaxTurns)
		}
		turnBoundary := a.config.MaxTurns > 0 && turn >= a.config.MaxTurns-1
		toolBoundary := a.config.MaxToolCalls > 0 && calls >= a.config.MaxToolCalls
		toolsAllowed := !forceFinal && !turnBoundary && !toolBoundary
		step := a.stepContext(turn, calls, toolsAllowed)
		step.ExternalContent = externalInput
		step.receiptChange, receiptChange = receiptChange, nil
		if wake() {
			pendingReceipts = nil
		}
		assembly, err := a.assemble(ctx, step)
		if err != nil {
			return err
		}
		if a.config.CheckRun != nil {
			if err := a.config.CheckRun(); err != nil {
				return err
			}
		}
		state(Checkpoint{State: CheckpointPlanning, Step: turn})
		stepCtx := ctx
		cancelStep := func() {}
		if a.config.ContinuousRun {
			stepCtx, cancelStep = context.WithTimeout(ctx, timeout)
		}
		response, err := a.stream(stepCtx, turn, assembly, send)
		cancelStep()
		if err != nil {
			// Keep what was already delivered. A stopped answer is still an answer the
			// person read, and the transcript is the only place it stays visible.
			if response.Content != "" || response.ReasoningContent != "" {
				response.Interrupted = true
				if appendErr := a.session.append(response); appendErr != nil {
					return errors.Join(err, appendErr)
				}
			}
			return err
		}
		if len(response.ToolCalls) == 0 {
			return a.session.append(response)
		}
		if !toolsAllowed {
			return errors.New("model requested tools after the final-response boundary")
		}
		// Commit complete assistant/tool batches. Incomplete streams execute nothing.
		batch := []Message{response}
		signatures := []string{}
		pollKeys := make([]string, len(response.ToolCalls))
		for i, call := range response.ToolCalls {
			args, decodeErr := decodeArguments([]byte(call.Function.Arguments))
			canonical := []byte(call.Function.Arguments)
			if decodeErr == nil {
				canonical, _ = json.Marshal(args)
				pollKeys[i] = pollKey(assembly.Tools.byName[call.Function.Name].definition, args)
			}
			signatures = append(signatures, call.Function.Name+"\x00"+string(canonical))
		}
		batchKey := batchDigest(signatures)
		repeated := batchKey == lastBatch && len(lastResults) == len(response.ToolCalls)
		loopKey, onlyPolls := loopBatchKey(signatures, pollKeys)
		var observed receiptGroup
		monitorStep := onlyPolls && a.config.ContinuousRun && a.config.ParkReceipt != nil && len(response.ToolCalls) <= MaxReceiptGroup
		looping := repetition.repeats(loopKey)
		if looping {
			forceFinal = true
		}
		waiting := false
		reused := false
		progressed := false
		results := []ToolResult{}
		for i := range response.ToolCalls {
			call := response.ToolCalls[i]
			view := presentTool(assembly.Tools, call)
			send(Event{Type: EventToolCallStart, ToolCall: &call, ToolView: &view})
			result := ToolResult{}
			if ctx.Err() != nil {
				result = normalizeToolResult(toolFailure("TOOL_CANCELED", "tool canceled before dispatch"))
			} else if looping {
				if i == 0 {
					result = normalizeToolResult(toolFailure("TOOL_LOOP", "the same sequence of tool requests and results has repeated without progress; summarize the work so far"))
				} else {
					result = normalizeToolResult(toolFailure("TOOL_SKIPPED", "not dispatched because the loop guard stopped this batch"))
				}
				result.CallID = call.ID
			} else if externalInput && (!admissibleWithExternalContent(call.Function.Name) || call.Function.Name == "study_surface_save" && !assembly.Tools.byName[call.Function.Name].definition.ApprovalRequired) {
				result = normalizeToolResult(toolFailure("EXTERNAL_CONTENT", "protected action unavailable after receiving external material"))
			} else if _, admitted := assembly.Tools.byName[call.Function.Name]; !admitted {
				result = normalizeToolResult(toolFailure("UNKNOWN_TOOL", "tool is not explicitly allowed for this step"))
			} else if pollKeys[i] == "" && repetition.blockedTool(call.Function.Name) {
				result = normalizeToolResult(toolFailure("REPEATED_FAILURE", "this tool returned the same failure repeatedly; use another approach or summarize the blocker"))
			} else if repeated && pollKeys[i] == "" {
				result = lastResults[i]
				result.CallID = call.ID
				reused = true
			} else if lastFailures[signatures[i]] {
				result = normalizeToolResult(toolFailure("REPEATED_FAILURE", "the previous step already failed for these exact arguments; inspect its result before continuing"))
				reused = true
			} else if a.config.MaxToolCalls > 0 && calls >= a.config.MaxToolCalls {
				result = normalizeToolResult(toolFailure("TOOL_LIMIT", "tool invocation limit reached"))
			} else if pollKeys[i] != "" && repetition.pacePoll(ctx, pollKeys[i]) != nil {
				result = normalizeToolResult(toolFailure("TOOL_CANCELED", "status query canceled before dispatch"))
			} else {
				calls++
				// Remembered for the next step's availability conditions: a tool this
				// turn already used should not lose its place to the budget, and a
				// capability in active use is evidence that it is needed.
				a.noteUsedTool(call.Function.Name)
				var recordErr error
				var notifyApproval func(ToolResult)
				if a.config.InteractiveApproval {
					notifyApproval = func(pending ToolResult) {
						if pending.Decision != nil && pending.Decision.Approval != nil {
							approval := pending.Decision.Approval
							state(Checkpoint{State: CheckpointApproval, Step: turn, CallID: call.ID,
								PendingApprovalID: approval.ID, ArgumentDigest: approval.Digest})
						}
						send(Event{Type: EventToolResult, ToolCall: &call, Result: &pending})
					}
				}
				callCtx := context.WithValue(toolCtx, externalContentKey{}, externalInput)
				if monitorStep {
					point := receiptPoint(turn, call, pollKeys[i])
					callCtx = context.WithValue(callCtx, monitorKey{}, receiptMonitor{point: point, park: a.config.ParkReceipt, mark: state, check: a.config.CheckRun, capture: observed.capture(signatures[i])})
				}
				if onlyPolls && repeated && len(lastResults) == 1 && len(pendingReceipts) < 2 && pollPending(lastResults[0]) {
					callCtx = context.WithValue(callCtx, receiptWaitKey{}, receiptWait{lastResults[0].Output, wake})
				}
				callCtx = context.WithValue(callCtx, admittedForInvestigation{}, assembly.Tools)
				callCtx = context.WithValue(callCtx, checkpointSinkKey{}, func(point Checkpoint) {
					point.Step = turn
					state(point)
				})
				result, recordErr = a.executor.execute(callCtx, assembly.Tools, call, a.config.Recorder, turn, notifyApproval)
				if recordErr != nil {
					results = append(results, result)
					send(Event{Type: EventToolResult, ToolCall: &call, Result: &result})
					return recordErr
				}
				progressed = progressed || result.Error == "" && pollKeys[i] == ""
			}
			results = append(results, result)
			waiting = waiting || pollKeys[i] != "" && pollPending(result)
			if result.Error == "" && result.Output != "" && externalToolResult(call.Function.Name) {
				externalInput = true
			}
			batch = append(batch, Message{Role: "tool", Content: result.modelContent(), ToolCallID: call.ID})
			send(Event{Type: EventToolResult, ToolCall: &call, Result: &result})
		}
		if err := a.session.append(batch...); err != nil {
			return err
		}
		if a.config.Recorder != nil {
			durable, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			err := a.session.Barrier(durable)
			cancel()
			if err != nil {
				return recordingError("step checkpoint", err)
			}
			send(Event{Type: EventCheckpoint, Step: turn + 1, HistoryIndex: len(a.session.Messages()), TaskPlan: a.taskPlan})
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if reused && !waiting && !progressed {
			forceFinal = true
		}
		if repetition.add(loopKey, onlyPolls, response.ToolCalls, results, pollKeys) {
			forceFinal = true
		}
		var park bool
		pendingReceipts, park = pendingReceipts.merge(observed, results, assembly.Tools)
		if park && !forceFinal {
			receiptChange, err = pendingReceipts.park(ctx, wake)
			pendingReceipts = nil
			if err != nil {
				return err
			}
		}
		lastBatch, lastResults = batchKey, results
		clear(lastFailures)
		for i, result := range results {
			if result.Error != "" {
				lastFailures[signatures[i]] = true
			}
		}
	}
}

// Only an observed tool result keeps browsing discoverable in a later turn.
func hasRecentWebResult(messages []Message) bool {
	results := make(map[string]bool)
	for i := len(messages) - 1; i >= 0; i-- {
		message := messages[i]
		if message.Role == "tool" {
			results[message.ToolCallID] = true
		}
		if message.Role == "assistant" {
			for _, call := range message.ToolCalls {
				if strings.HasPrefix(call.Function.Name, "web_") && results[call.ID] {
					return true
				}
			}
		}
	}
	return false
}
