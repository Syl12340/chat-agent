package webscript

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"chat-agent/internal/webtools"
)

// A long plan can be handed to a job and read or cancelled by operation id. This is
// the contract that makes a dropped connection survivable: the caller asks what
// happened instead of doing the work twice.
func TestBackgroundRunIsReadableAndCancellable(t *testing.T) {
	env, source, _ := newEnv(t)
	blocked := "https://example.com/slow"
	source.mu.Lock()
	source.blocked = blocked
	source.pages[blocked] = homeHTML
	source.mu.Unlock()

	started := runRequest(t, env, Request{Background: true, Steps: []Step{
		{Op: OpPageOpen, URL: blocked, As: "slow"},
	}})
	if !started.OK || started.Status != StatusRunning || started.OperationID == "" {
		t.Fatalf("a background run must return its identity immediately: %+v", started)
	}
	if !strings.Contains(started.Next, "status") {
		t.Fatalf("the reply must say how to read it: %q", started.Next)
	}

	running := runRequest(t, env, Request{Action: ActionStatus, OperationID: started.OperationID})
	if running.Status != StatusRunning {
		t.Fatalf("the operation should still be running: %+v", running)
	}

	cancelled := runRequest(t, env, Request{Action: ActionCancel, OperationID: started.OperationID})
	if !cancelled.OK || cancelled.OperationID != started.OperationID {
		t.Fatalf("cancel was not accepted: %+v", cancelled)
	}

	final := waitTerminal(t, env, started.OperationID)
	if final.Status != StatusCancelled {
		t.Fatalf("a cancelled run must say so: %+v", final)
	}
	if final.Failure == nil || final.Failure.Code != CodeOperationCancelled {
		t.Fatalf("the cancellation needs its own code: %+v", final.Failure)
	}
	if final.Budget == nil || final.Budget.StepsUsed != 0 {
		t.Fatalf("nothing completed, and the reply must say so: %+v", final.Budget)
	}
}

// Asking for the result of an operation that already ran returns the recorded reply.
// Running the same plan again because a reply was lost is exactly what this prevents.
func TestRepeatedOperationReturnsTheRecordedResult(t *testing.T) {
	env, source, _ := newEnv(t)
	request := Request{OperationID: "ws_recorded", Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
	}}
	first := runRequest(t, env, request)
	if !first.OK || first.OperationID != "ws_recorded" || source.fetchCount() != 1 {
		t.Fatalf("the first run failed: %+v", first.Failure)
	}
	second := runRequest(t, env, request)
	if !second.OK || !second.Replayed {
		t.Fatalf("the second call must replay, not re-run: %+v", second)
	}
	if second.OperationID != first.OperationID {
		t.Fatalf("the identity changed: %q vs %q", second.OperationID, first.OperationID)
	}
	if source.fetchCount() != 1 {
		t.Fatalf("the plan ran twice: %d fetches", source.fetchCount())
	}

	conflict := runRequest(t, env, Request{OperationID: "ws_recorded", Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "other"},
	}})
	if conflict.OK || conflict.Failure == nil || conflict.Failure.Code != CodeOperationConflict {
		t.Fatalf("a different plan under a used id must be refused: %+v", conflict.Failure)
	}
}

// Losing the caller mid-plan does not mean the plan failed: it means this host cannot
// say what happened next. The envelope says so, keeps what finished, and the recorded
// operation answers a later query with the same facts.
func TestInterruptedCallReportsOutcomeUnknown(t *testing.T) {
	env, source, _ := newEnv(t)
	source.mu.Lock()
	source.pages["https://example.com/second"] = homeHTML
	// The second fetch is where the caller disappears: the hook cancels the call and
	// the fetch then waits on the cancelled context, which is what a dropped
	// connection looks like from inside a step.
	source.blocked = "https://example.com/second"
	source.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fetches atomic.Int32
	source.onFetch = func(string) {
		if fetches.Add(1) == 2 {
			cancel()
		}
	}
	parsed, err := ParseRequest(mustMarshal(t, Request{OperationID: "ws_interrupted", Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageOpen, URL: "https://example.com/second", As: "second"},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := env.Run(ctx, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if envelope.Status != StatusOutcomeUnknown || envelope.OK {
		t.Fatalf("an interrupted plan must not claim success: %+v", envelope)
	}
	if envelope.Failure == nil || envelope.Failure.Code != CodeOutcomeUnknown {
		t.Fatalf("the outcome must be marked unknown: %+v", envelope.Failure)
	}
	if _, kept := envelope.Results["home"]; !kept {
		t.Fatalf("the completed step was lost: %+v", envelope.Results)
	}
	if !strings.Contains(envelope.Next, "status") {
		t.Fatalf("the reply must send the caller to the operation: %q", envelope.Next)
	}

	// The recorded operation answers the same question later, which is the whole point.
	later := runRequest(t, env, Request{Action: ActionStatus, OperationID: "ws_interrupted"})
	if later.OperationID != "ws_interrupted" || later.Status != StatusOutcomeUnknown {
		t.Fatalf("the operation record lost the outcome: %+v", later)
	}
}

func TestOperationReceiptSurvivesRuntimeReplacement(t *testing.T) {
	env, _, _ := newEnv(t)
	dir := t.TempDir()
	env.Runtime = NewPersistentRuntime(dir)
	env.HostOperationID = "receipt-original"
	request := Request{Steps: []Step{{Op: OpPageOpen, URL: homeURL, As: "home"}}}
	first := runRequest(t, env, request)
	if !first.OK || len(first.Sources) != 1 {
		t.Fatalf("initial web operation: %+v", first)
	}
	env.Runtime.Close()
	env.Runtime = NewPersistentRuntime(dir)
	status := runRequest(t, env, Request{Action: ActionStatus, OperationID: first.OperationID})
	if !status.OK || status.Status != StatusSucceeded || len(status.Sources) != 1 {
		t.Fatalf("terminal receipt lost after replacing the runtime: %+v", status)
	}
	entry := &operation{id: "receipt-uncertain", session: env.Session, digest: request.digest(), started: time.Now(), stepCount: 1}
	if err := env.Runtime.ops.prepareReceipt(entry); err != nil {
		t.Fatal(err)
	}
	status = runRequest(t, env, Request{Action: ActionStatus, OperationID: entry.id})
	if status.Status != StatusOutcomeUnknown {
		t.Fatalf("interrupted receipt should remain uncertain: %+v", status)
	}
	env.Session = "some-other-conversation"
	status = runRequest(t, env, Request{Action: ActionStatus, OperationID: first.OperationID})
	if status.OK || len(status.Sources) != 0 {
		t.Fatalf("web receipt leaked across conversations: %+v", status)
	}
}

// The page store is what makes a continuation cheap, so it is bounded on purpose: the
// oldest handle of a conversation is dropped and the error says to open again.
func TestPageStoreDropsTheOldestHandle(t *testing.T) {
	env, _, _ := newEnv(t)
	env.Limits = Limits{MaxFetches: 12}
	var steps []Step
	for index := 0; index < webtools.MaxObservationsPerSession+1; index++ {
		url := "https://example.com/page/" + string(rune('a'+index))
		env.Source.(*fakeSource).mu.Lock()
		env.Source.(*fakeSource).pages[url] = homeHTML
		env.Source.(*fakeSource).mu.Unlock()
		steps = append(steps, Step{Op: OpPageOpen, URL: url, As: "p" + string(rune('a'+index))})
	}
	envelope := runRequest(t, env, Request{Steps: steps})
	if !envelope.OK {
		t.Fatalf("the opens failed: %+v", envelope.Failure)
	}
	first := object(t, envelope.Results["pa"])
	gone := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: first["page_id"].(string)},
	}})
	if gone.OK || gone.Failure == nil || gone.Failure.Code != CodeUnknownRef {
		t.Fatalf("the dropped handle must be refused: %+v", gone.Failure)
	}
	if !strings.Contains(gone.Failure.Message, "open the address again") {
		t.Fatalf("the refusal must say what to do: %q", gone.Failure.Message)
	}
	last := object(t, envelope.Results["pi"])
	kept := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageUse, PageID: last["page_id"].(string), As: "again"},
	}})
	if !kept.OK {
		t.Fatalf("the newest handle must still be usable: %+v", kept.Failure)
	}
}

// data.* narrows what was already fetched, inside the same call.
func TestDataStepsFilterSortAndCount(t *testing.T) {
	env, source, _ := newEnv(t)
	source.results = []webtools.Result{
		{Title: "课程目录 2026", URL: homeURL, Snippet: "春季课程"},
		{Title: "图书馆开放时间", URL: "https://example.com/library", Snippet: "别的内容"},
	}
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpWebSearch, Query: "课程 目录", As: "hits"},
		{Op: OpDataFilter, From: "hits", Field: "title", Filter: "课程", As: "courses"},
		{Op: OpDataCount, From: "courses", As: "total"},
		{Op: OpPageOpen, From: "hits", Index: 0, As: "home"},
		{Op: OpPageTable, From: "home", Index: 0, As: "rows"},
		{Op: OpDataSort, From: "rows", Field: "1", Desc: true, As: "sorted"},
		{Op: OpDataTake, From: "sorted", Offset: 0, Limit: 2, As: "top"},
	}})
	if !envelope.OK {
		t.Fatalf("the data pipeline failed: %+v", envelope.Failure)
	}
	if total := object(t, envelope.Results["total"])["count"]; asInt(t, total) != 1 {
		t.Fatalf("expected one matching search result, got %v", total)
	}
	top := list(t, object(t, envelope.Results["top"])["items"])
	if len(top) != 2 {
		t.Fatalf("data.take did not bound the rows: %v", top)
	}
	if rows := list(t, object(t, envelope.Results["sorted"])["items"]); len(rows) != 3 {
		t.Fatalf("the sort lost rows: %v", rows)
	}
	if len(envelope.Sources) != 3 {
		// One page fetch plus the two search hits: provenance covers both kinds.
		t.Fatalf("provenance should cover search and fetch: %+v", envelope.Sources)
	}
}

// Export has to produce a file a person can open, in the format that was asked for.
func TestExportsRenderTheFormatsTheyPromise(t *testing.T) {
	env, _, root := newEnv(t)
	envelope := runRequest(t, env, Request{Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageLinks, From: "home", As: "nav"},
		{Op: OpExport, From: "nav", Name: "out/links.json", Format: "json", As: "json"},
		{Op: OpExport, From: "home", Name: "out/page.md", Format: "md", As: "md"},
		{Op: OpExport, From: "home", Name: "out/page.txt", Format: "txt", As: "txt"},
		{Op: OpExport, From: "nav", Name: "out/links.csv", Format: "csv", As: "csv"},
		{Op: OpArtifacts, As: "listing"},
	}})
	if !envelope.OK {
		t.Fatalf("exports failed: %+v", envelope.Failure)
	}
	if len(envelope.Artifacts) != 4 {
		t.Fatalf("expected four artifacts, got %+v", envelope.Artifacts)
	}
	raw, err := os.ReadFile(filepath.Join(root, "out", "links.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded []any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("the json export is not a list: %v\n%s", err, raw)
	}
	if len(decoded) != 3 {
		t.Fatalf("the json export lost links: %s", raw)
	}
	markdown, err := os.ReadFile(filepath.Join(root, "out", "page.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(markdown), "# 2026 年春季课程") {
		t.Fatalf("the markdown export lost the structure: %s", markdown)
	}
	csvText, err := os.ReadFile(filepath.Join(root, "out", "links.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(csvText), "ref,text,url") && !strings.Contains(string(csvText), "context,ref") {
		t.Fatalf("the csv export has no header of the item keys: %s", csvText)
	}
	listing := object(t, envelope.Results["listing"])
	if asInt(t, listing["count"]) != 4 {
		t.Fatalf("artifacts.list lost an artifact: %+v", listing)
	}
}

// continue_on_error is opt-in, and even then the reply is partial, not successful, and
// names the step that failed.
func TestContinueOnErrorStillReportsTheFailure(t *testing.T) {
	env, source, _ := newEnv(t)
	source.failures["https://example.com/missing"] = &webtools.Failure{Stage: webtools.StageStatus, Code: webtools.CodeNotFound, Message: "the page does not exist", Status: 404}
	envelope := runRequest(t, env, Request{ContinueOnError: true, Steps: []Step{
		{Op: OpPageOpen, URL: homeURL, As: "home"},
		{Op: OpPageOpen, URL: "https://example.com/missing", As: "gone"},
		{Op: OpPageLinks, From: "home", As: "nav"},
	}})
	if envelope.Status != StatusPartial || envelope.OK {
		t.Fatalf("a plan with a failed step is partial, not successful: %+v", envelope)
	}
	if envelope.Failure == nil || envelope.Failure.Code != webtools.CodeNotFound {
		t.Fatalf("the failure was lost: %+v", envelope.Failure)
	}
	if envelope.StepErrors["gone"] == nil {
		t.Fatalf("the failed step must be named: %+v", envelope.StepErrors)
	}
	if _, kept := envelope.Results["nav"]; !kept {
		t.Fatalf("the step after the failure did not run: %+v", envelope.Results)
	}
	if _, invented := envelope.Results["gone"]; invented {
		t.Fatal("a failed step must not produce a result")
	}
}

// Status and cancel are the operation surface; they answer rather than fail silently.
func TestOperationActionsAreStrict(t *testing.T) {
	env, _, _ := newEnv(t)
	for _, action := range []string{ActionStatus, ActionCancel} {
		missing := runRequest(t, env, Request{Action: action})
		if missing.OK || missing.Failure == nil || missing.Failure.Code != CodeInvalidRequest {
			t.Fatalf("%s without an id must be refused: %+v", action, missing.Failure)
		}
		unknown := runRequest(t, env, Request{Action: action, OperationID: "ws_nothing"})
		if unknown.OK || unknown.Failure == nil || unknown.Failure.Code != CodeOperationUnknown {
			t.Fatalf("%s on an unknown id must be refused: %+v", action, unknown.Failure)
		}
	}
	// Another conversation's operation is not visible either.
	env2, _, _ := newEnv(t)
	env2.Session = "other-conversation"
	foreign := runRequest(t, env2, Request{Action: ActionStatus, OperationID: "ws_recorded"})
	if foreign.OK || foreign.Failure == nil || foreign.Failure.Code != CodeOperationUnknown {
		t.Fatalf("operations must be scoped to a conversation: %+v", foreign.Failure)
	}
}

func waitTerminal(t *testing.T, env *Environment, id string) Envelope {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		envelope := runRequest(t, env, Request{Action: ActionStatus, OperationID: id})
		if envelope.Status != StatusRunning {
			return envelope
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the background run did not finish in time")
	return Envelope{}
}

func mustMarshal(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
