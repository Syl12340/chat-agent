package workspace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/webtools"
)

// registeredTools loads the plugin the way the host does - manifest validation,
// policy, Register, Start - and returns the tools the executor would actually see.
//
// The point of this test file is that it never calls a handler directly to find it:
// the tool comes out of the catalog, so a tool that is registered, declared and
// schema-valid is the same object a model-facing step would be offered.
func registeredTools(t *testing.T) map[string]pluginapi.Tool {
	t.Helper()
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	plugin, err := New(root, filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	// A real client, configured for one host. Nothing in this test reaches the
	// network: an address outside the allowlist is refused before any dial.
	client, err := webtools.New(webtools.Config{Enabled: true, AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	plugin.SetWeb(client)

	policy, err := pluginapi.NewPolicy(nil, []string{ID + ":" + Permission})
	if err != nil {
		t.Fatal(err)
	}
	loader := pluginapi.NewLoader()
	loader.SetPolicy(policy)
	loader.Add(plugin)
	catalog, err := loader.Load()
	if err != nil {
		t.Fatalf("the plugin no longer loads: %v", err)
	}
	if err := catalog.StartAll(context.Background(), func(pluginapi.Manifest) pluginapi.Host { return granted{} }); err != nil {
		t.Fatalf("the plugin did not start: %v", err)
	}
	t.Cleanup(func() { catalog.StopAll(context.Background()) })

	tools := map[string]pluginapi.Tool{}
	for _, loaded := range catalog.Tools() {
		if loaded.PluginID != ID {
			continue
		}
		tools[loaded.Tool.Name] = loaded.Tool
	}
	return tools
}

// A tool the model can see is a schema plus a handler. Both have to be real, and the
// workspace plugin now offers two web tools: the v1 shell path and v2 web_script.
func TestRegisteredWebToolsHaveUsableSchemas(t *testing.T) {
	tools := registeredTools(t)
	for _, name := range []string{"workspace_download", "web_exec", "web_script"} {
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("%s is not registered; registered: %v", name, keys(tools))
		}
		if err := probe.ValidateParameters(tool.Parameters); err != nil {
			t.Fatalf("%s has a schema the executor cannot read: %v", name, err)
		}
		if tool.Handler == nil || tool.Description == "" || tool.Usage == "" {
			t.Fatalf("%s is not usable: description=%q usage=%q handler=%v", name, tool.Description, tool.Usage, tool.Handler != nil)
		}
	}
}

// The v1 contract is untouched. An existing caller passes url+command (+ optional
// mode) and must still be accepted by the schema; web_script must not have redefined
// that name.
func TestWebExecV1ContractIsUnchanged(t *testing.T) {
	tools := registeredTools(t)
	exec := tools["web_exec"]
	for _, arguments := range []string{
		`{"url":"https://example.com/report.html","command":"head -c 200 {page}"}`,
		`{"url":"https://example.com/report.html","command":"wc -c {page}","mode":"workspace-write"}`,
	} {
		if err := probe.ValidateArguments(exec.Parameters, json.RawMessage(arguments)); err != nil {
			t.Fatalf("a v1 call was rejected by the schema: %v (%s)", err, arguments)
		}
	}
	// The v1 schema still demands url and command and still offers only the two modes.
	for _, arguments := range []string{
		`{"command":"wc -c {page}"}`,
		`{"url":"https://example.com/","command":"wc -c {page}","mode":"root"}`,
	} {
		if err := probe.ValidateArguments(exec.Parameters, json.RawMessage(arguments)); err == nil {
			t.Fatalf("the v1 schema accepted an invalid call: %s", arguments)
		}
	}
	if !strings.Contains(string(exec.Parameters), `"{page}"`) && !strings.Contains(exec.Description, "{page}") {
		t.Fatal("the v1 tool must keep describing the {page} placeholder")
	}
}

// web_script's schema is what a model copies, so it has to accept exactly the calls
// the handler understands and refuse the rest at the executor boundary.
func TestWebScriptSchemaAcceptsPlansAndRefusesJunk(t *testing.T) {
	tools := registeredTools(t)
	script := tools["web_script"]
	valid := []string{
		`{"action":"run","steps":[{"op":"page.open","url":"https://example.com/","as":"home"}]}`,
		`{"action":"run","steps":[{"op":"page.open","url":"https://example.com/","as":"home"},{"op":"page.links","from":"home","limit":5,"as":"nav"}],"state":{"page_id":"p1"}}`,
		`{"action":"run","background":true,"steps":[{"op":"web.info"}],"deadline_seconds":45,"continue_on_error":true}`,
		`{"action":"help","topic":"ops"}`,
		`{"action":"status","operation_id":"ws_0123456789abcdef"}`,
		`{"action":"cancel","operation_id":"ws_0123456789abcdef"}`,
		`{"target":"browser","steps":[{"op":"page.open","url":"https://example.com/"}]}`,
	}
	for _, arguments := range valid {
		if err := probe.ValidateArguments(script.Parameters, json.RawMessage(arguments)); err != nil {
			t.Fatalf("a valid web_script call was rejected: %v (%s)", err, arguments)
		}
	}
	invalid := []string{
		`{"action":"screenshot","steps":[{"op":"web.info"}]}`,
		`{"action":"run","steps":[]}`,
		`{"action":"run","steps":[{"op":"web.info"}],"deadline_seconds":0}`,
		`{"action":"run","steps":[{"op":"web.info"}],"target":"tor"}`,
		`{"action":"run","steps":[{"op":"web.info"}],"unknown_field":1}`,
	}
	for _, arguments := range invalid {
		if err := probe.ValidateArguments(script.Parameters, json.RawMessage(arguments)); err == nil {
			t.Fatalf("the schema accepted an invalid call: %s", arguments)
		}
	}
}

// The registered handler, called through the catalog, reaches the workspace and the
// page store exactly as the plugin does - no direct handler call, no test-only wiring.
func TestWebScriptThroughTheRegisteredTool(t *testing.T) {
	tools := registeredTools(t)
	script := tools["web_script"]
	ctx := probe.ToolContext(context.Background(), "session-registered", "role-test", "call-1", "op-registered")

	help := callTool(t, script, ctx, `{"action":"help","topic":"ops"}`)
	if help.Status != "succeeded" || help.Help == nil || help.Protocol != "webscript/1" {
		t.Fatalf("help through the registered tool is wrong: %+v", help)
	}

	// A destination outside the configured allowlist is refused by the shared egress
	// policy, which is also proof that the handler uses the host client rather than
	// its own.
	refused := callTool(t, script, ctx, `{"action":"run","steps":[{"op":"page.open","url":"https://not-allowed.test/page"}]}`)
	if refused.OK || refused.Error == nil {
		t.Fatalf("a refused destination must be reported: %+v", refused)
	}
	if refused.Error.Code != webtools.CodePolicyDenied || refused.Error.Stage != webtools.StagePolicy {
		t.Fatalf("the failure must keep the shared policy codes: %+v", refused.Error)
	}
	if refused.OperationID == "" {
		t.Fatal("every run must be identifiable by its operation id")
	}

	// The confirm-only path: the operation is recorded, so a retry after a lost reply
	// asks for the result instead of re-running.
	repeated := callTool(t, script, ctx, `{"action":"run","operation_id":"`+refused.OperationID+`","steps":[{"op":"page.open","url":"https://not-allowed.test/page"}]}`)
	if !repeated.Replayed || repeated.OperationID != refused.OperationID {
		t.Fatalf("the recorded operation was not returned: %+v", repeated)
	}
}

// The workspace ops go through the same path filter the other workspace tools use.
func TestWebScriptWorkspaceOpsUseThePluginPathFilter(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes", "plan.md"), []byte("# plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, script := loadWithRoot(t, root)
	// The harness dispatches each tool call with its own operation id, so each call
	// here gets one too: an operation id identifies one dispatched call, not a session.
	read := callTool(t, script, probe.ToolContext(context.Background(), "session-workspace", "role-test", "call-2", "op-workspace-1"),
		`{"action":"run","steps":[{"op":"workspace.read","path":"notes/plan.md","as":"file"}]}`)
	if !read.OK {
		t.Fatalf("reading an approved file failed: %+v", read.Error)
	}
	results, _ := read.Results["file"].(map[string]any)
	if text, _ := results["text"].(string); !strings.Contains(text, "# plan") {
		t.Fatalf("the file was not read: %+v", results)
	}
	escaped := callTool(t, script, probe.ToolContext(context.Background(), "session-workspace", "role-test", "call-3", "op-workspace-2"),
		`{"action":"run","steps":[{"op":"workspace.read","path":"../outside.md"}]}`)
	if escaped.OK || escaped.Error == nil || escaped.Error.Code != "WORKSPACE_PATH" {
		t.Fatalf("a path outside the workspace must be refused: %+v", escaped.Error)
	}
}

// loadWithRoot registers the plugin against one prepared workspace root.
func loadWithRoot(t *testing.T, root string) (*pluginapi.Catalog, pluginapi.Tool) {
	t.Helper()
	plugin, err := New(root, filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	client, err := webtools.New(webtools.Config{Enabled: true, AllowedHosts: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	plugin.SetWeb(client)
	policy, err := pluginapi.NewPolicy(nil, []string{ID + ":" + Permission})
	if err != nil {
		t.Fatal(err)
	}
	loader := pluginapi.NewLoader()
	loader.SetPolicy(policy)
	loader.Add(plugin)
	catalog, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := catalog.StartAll(context.Background(), func(pluginapi.Manifest) pluginapi.Host { return granted{} }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { catalog.StopAll(context.Background()) })
	loaded, ok := catalog.Tool("web_script")
	if !ok {
		t.Fatal("web_script is not registered")
	}
	return catalog, loaded.Tool
}

// callTool is the executor's half of the contract: validate the arguments against the
// schema, then hand the handler the context the executor would build.
func callTool(t *testing.T, tool pluginapi.Tool, ctx context.Context, arguments string) envelope {
	t.Helper()
	if err := probe.ValidateArguments(tool.Parameters, json.RawMessage(arguments)); err != nil {
		t.Fatalf("the arguments do not match the registered schema: %v (%s)", err, arguments)
	}
	result, err := tool.Handler(ctx, json.RawMessage(arguments))
	if err != nil {
		t.Fatalf("the handler returned an error instead of an envelope: %v", err)
	}
	var out envelope
	if err := json.Unmarshal([]byte(result.Output), &out); err != nil {
		t.Fatalf("the tool output is not JSON: %v\n%s", err, result.Output)
	}
	return out
}

// envelope is the part of the web_script reply these tests read.
type envelope struct {
	Protocol    string                 `json:"protocol"`
	OK          bool                   `json:"ok"`
	Status      string                 `json:"status"`
	OperationID string                 `json:"operation_id"`
	Replayed    bool                   `json:"replayed"`
	Results     map[string]any         `json:"results"`
	StateSHA256 string                 `json:"state_sha256"`
	Next        string                 `json:"next"`
	Help        *struct{ Text string } `json:"help"`
	Budget      *struct {
		StepsUsed   int   `json:"steps_used"`
		StepsLimit  int   `json:"steps_limit"`
		FetchesUsed int   `json:"fetches_used"`
		ElapsedMS   int64 `json:"elapsed_ms"`
		DeadlineMS  int64 `json:"deadline_ms"`
	} `json:"budget"`
	Sources []struct {
		URL      string `json:"url"`
		Via      string `json:"via"`
		PageID   string `json:"page_id"`
		Revision int    `json:"revision"`
	} `json:"sources"`
	Error *struct {
		Stage  string `json:"stage"`
		Code   string `json:"code"`
		Status int    `json:"http_status"`
	} `json:"error"`
}

func keys(tools map[string]pluginapi.Tool) []string {
	out := make([]string, 0, len(tools))
	for name := range tools {
		out = append(out, name)
	}
	return out
}
