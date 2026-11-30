package workspace

import (
	"context"
	"encoding/json"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/webtools"
	"chat-agent/plugins/builtin/search"
)

// TestLiveWebScriptPlan is the real end-to-end check: it goes through the loaded
// catalog, the registered schema and the registered handler, fetches a public page
// with the host's egress client, and publishes an export into an approved workspace.
//
// It is skipped by default because it needs the public internet and a third-party
// site; set CA_WEB_LIVE_URL to a public HTTPS page to run it:
//
//	CA_WEB_LIVE_URL="https://en.wikipedia.org/wiki/Go_(programming_language)" go test ./plugins/builtin/workspace -run TestLiveWebScriptPlan -v
func TestLiveWebScriptPlan(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("CA_WEB_LIVE_URL"))
	if target == "" {
		t.Skip("set CA_WEB_LIVE_URL to a public HTTPS page to exercise the live plan through the registered tool")
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		t.Fatalf("CA_WEB_LIVE_URL must be a public HTTPS address, got %q", target)
	}
	root := filepath.Join(t.TempDir(), "ws")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	plugin, err := New(root, filepath.Join(t.TempDir(), "data"), "")
	if err != nil {
		t.Fatal(err)
	}
	browserSocket := os.Getenv("CA_LIVE_BROWSER_SOCKET")
	client, err := webtools.New(webtools.Config{Enabled: true, AllowedHosts: []string{parsed.Hostname()}, BrowserSocket: browserSocket})
	if err != nil {
		t.Fatal(err)
	}
	plugin.SetWeb(client)
	policy, err := pluginapi.NewPolicy(nil, []string{ID + ":" + Permission, search.PluginID + ":network:public-https"})
	if err != nil {
		t.Fatal(err)
	}
	loader := pluginapi.NewLoader()
	loader.SetPolicy(policy)
	loader.Add(plugin)
	loader.Add(search.New(client))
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

	plan := map[string]any{
		"action": "run",
		"steps": []map[string]any{
			{"op": "page.open", "url": target, "as": "home"},
			{"op": "page.content", "from": "home", "limit": 1200, "as": "body"},
			{"op": "page.links", "from": "home", "limit": 8, "as": "nav"},
			{"op": "artifacts.export", "from": "nav", "name": "exports/live-links.csv", "format": "csv"},
			{"op": "workspace.download", "url": target, "path": "inputs/page.html", "as": "original"},
		},
		"state": map[string]any{"phase": "live-verification"},
	}
	if browserSocket != "" {
		steps := plan["steps"].([]map[string]any)
		plan["steps"] = append(steps, map[string]any{
			"op": "page.screenshot", "from": "home", "path": "exports/viewport.png", "as": "capture",
		})
	}
	arguments, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	ctx := probe.ToolContext(context.Background(), "session-live", "role-live", "call-live", "op-live-1")
	result := callTool(t, loaded.Tool, ctx, string(arguments))
	output, marshalErr := json.MarshalIndent(result, "", "  ")
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	t.Logf("open + content + links + export envelope:\n%s", output)

	if !result.OK || result.Status != "succeeded" {
		t.Fatalf("the live plan failed: %+v", result.Error)
	}
	home, ok := result.Results["home"].(map[string]any)
	if !ok || home["page_id"] == "" || home["page_id"] == nil {
		t.Fatalf("the page handle is missing: %+v", result.Results)
	}
	download := objectOf(objectOf(result.Results["original"])["artifact"])
	digest, _ := download["sha256"].(string)
	if digest == "" || download["path"] != "inputs/page.html" {
		t.Fatalf("the original did not produce a file receipt: %v", download)
	}
	file, _, _, _, err := OpenDownload(root, "inputs/page.html", digest)
	if err != nil {
		t.Fatal(err)
	}
	file.Close()
	if browserSocket != "" {
		receipt := objectOf(objectOf(result.Results["capture"])["artifact"])
		digest, _ := receipt["sha256"].(string)
		image, _, mediaType, _, err := OpenDownload(root, "exports/viewport.png", digest)
		if err != nil {
			t.Fatal(err)
		}
		config, err := png.DecodeConfig(image)
		image.Close()
		if err != nil || receipt["format"] != "png" || len(digest) != 64 || mediaType != "image/png" || config.Width != 1000 || config.Height != 760 {
			t.Fatalf("invalid screenshot or receipt: %+v, %+v, %v", receipt, config, err)
		}
	}
	reader, exists := catalog.Tool("web_read")
	if !exists {
		t.Fatal("web_read is not registered")
	}
	readArgs, _ := json.Marshal(map[string]any{"page_id": home["page_id"], "revision": home["revision"], "view": "outline"})
	view, err := reader.Tool.Handler(ctx, readArgs)
	if err != nil || !strings.Contains(view.Output, webtools.PageCitation(home["page_id"].(string), asInt(t, home["revision"]))) {
		t.Fatalf("web_read did not reuse the script observation: %v", err)
	}
	other := probe.ToolContext(context.Background(), "foreign-session", "role-live", "read", "op-foreign")
	if _, err := reader.Tool.Handler(other, readArgs); err == nil {
		t.Fatal("another conversation could see the observation")
	}
	defer func() {
		opener, exists := catalog.Tool("web_open")
		if !exists {
			t.Fatal("web_open is not registered")
		}
		openArgs, _ := json.Marshal(map[string]any{"url": target})
		if _, err := opener.Tool.Handler(ctx, openArgs); err != nil {
			t.Fatal(err)
		}
		reuseArgs, _ := json.Marshal(map[string]any{"steps": []map[string]any{
			{"op": "page.use", "page_id": home["page_id"], "revision": home["revision"]},
		}})
		reuse := callTool(t, loaded.Tool, probe.ToolContext(context.Background(), "session-live", "role-live", "read", "op-live-4"), string(reuseArgs))
		if reuse.Error == nil || reuse.Error.Code != "STALE_REF" {
			t.Fatalf("web_script accepted a stale observation after web_open: %+v", reuse.Error)
		}
	}()
	body, ok := result.Results["body"].(map[string]any)
	if !ok {
		t.Fatalf("the content step produced nothing: %+v", result.Results)
	}
	if text, _ := body["text"].(string); len(text) < 200 {
		t.Fatalf("the content step read too little text: %q", text)
	}
	nav, ok := result.Results["nav"].(map[string]any)
	if !ok {
		t.Fatalf("the links step produced nothing: %+v", result.Results)
	}
	links, _ := nav["links"].([]any)
	if len(links) == 0 {
		t.Fatalf("no links were read from the live page: %+v", nav)
	}
	exported, err := os.ReadFile(filepath.Join(root, "exports", "live-links.csv"))
	if err != nil {
		t.Fatalf("the export was not written: %v", err)
	}
	if len(exported) == 0 || !strings.Contains(string(exported), "https://") {
		t.Fatalf("the export does not hold the links: %s", exported)
	}
	t.Logf("page=%s title=%q kind=%v links=%d tables=%d text_bytes=%d truncated=%v",
		home["url"], home["title"], home["kind"], len(links), asInt(t, home["table_count"]), asInt(t, home["text_bytes"]), home["truncated"])
	pageText, _ := body["text"].(string)
	t.Logf("content head:\n%s", head(pageText, 300))
	t.Logf("first exported link: %v -> %v", objectOf(links[0])["text"], objectOf(links[0])["url"])
	t.Logf("links csv head:\n%s", head(string(exported), 320))

	// If the live page has a table, read it through the same registered tool and
	// export the rows: that is the part of the object model a static reader is for.
	outlinePlan := map[string]any{"action": "run", "steps": []map[string]any{
		{"op": "page.use", "page_id": home["page_id"], "as": "again"},
		{"op": "page.outline", "from": "again", "as": "shape"},
	}}
	outlineArguments, err := json.Marshal(outlinePlan)
	if err != nil {
		t.Fatal(err)
	}
	outline := callTool(t, loaded.Tool, probe.ToolContext(context.Background(), "session-live", "role-live", "call-live", "op-live-2"), string(outlineArguments))
	if !outline.OK {
		t.Fatalf("restoring the page and reading its outline failed: %+v", outline.Error)
	}
	shape := outline.Results["shape"].(map[string]any)
	tables, _ := shape["tables"].([]any)
	if len(tables) == 0 {
		t.Logf("the live page has no table; skipping the table and row-export half")
		return
	}
	tableRef := tables[0].(map[string]any)["ref"]
	tablePlan := map[string]any{"action": "run", "steps": []map[string]any{
		{"op": "page.use", "page_id": home["page_id"], "as": "again"},
		{"op": "page.table", "from": "again", "ref": tableRef, "as": "rows"},
		{"op": "artifacts.export", "from": "rows", "name": "exports/live-table.csv", "format": "csv"},
	}}
	tableArguments, err := json.Marshal(tablePlan)
	if err != nil {
		t.Fatal(err)
	}
	table := callTool(t, loaded.Tool, probe.ToolContext(context.Background(), "session-live", "role-live", "call-live", "op-live-3"), string(tableArguments))
	tableOutput, _ := json.MarshalIndent(table, "", "  ")
	t.Logf("table + export envelope:\n%s", tableOutput)
	if !table.OK {
		t.Fatalf("reading the live table failed: %+v", table.Error)
	}
	rows := table.Results["rows"].(map[string]any)["rows"].([]any)
	if len(rows) == 0 {
		t.Fatal("the table step returned no rows")
	}
	csvRows, err := os.ReadFile(filepath.Join(root, "exports", "live-table.csv"))
	if err != nil || len(csvRows) == 0 {
		t.Fatalf("the table export was not written: %v", err)
	}
	t.Logf("exported %d table rows (%d bytes of csv)", len(rows), len(csvRows))
	t.Logf("table csv head:\n%s", head(string(csvRows), 400))
}

// objectOf, asInt and head keep the log statements readable without another helper
// file: numbers arrive as float64 after the envelope is decoded, and a long page has
// to be trimmed before it lands in a test log.
func objectOf(value any) map[string]any {
	out, _ := value.(map[string]any)
	return out
}

func asInt(t *testing.T, value any) int {
	t.Helper()
	switch typed := value.(type) {
	case float64:
		return int(typed)
	case int:
		return typed
	}
	t.Fatalf("expected a number, got %T", value)
	return 0
}

func head(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	value = value[:limit]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value + "…"
}
