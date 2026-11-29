package api

import (
	"context"
	"sort"
	"testing"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
	"chat-agent/internal/webtools"
)

// A tool whose parameter schema the validator cannot read does not fail at
// registration. It fails when a turn assembles its tools, which means every
// conversation breaks at once and the only clue is a line in the server log.
//
// That happened once: a schema carried "pattern", the validator rejects unknown
// keywords, and every turn answered "生成未完成". This test walks the tools a turn
// would actually be offered, so the same mistake fails here, next to its cause.
func TestEveryAdmittedToolSchemaCanBeParsed(t *testing.T) {
	// Grant the workspace permission so its tools are admitted: an unloaded plugin
	// would let this pass without checking anything.
	policy, err := pluginapi.NewPolicy(nil, []string{"builtin.workspace:filesystem:workspace://server"})
	if err != nil {
		t.Fatal(err)
	}
	agent := probe.DefaultConfig()
	agent.BaseURL, agent.Model, agent.APIKey = "https://example.invalid/v1", "fixture", "fixture-only"
	cfg := Config{
		Agent:       agent,
		AccessToken: "tool-schema-fixture-token-over-32-chars",
		DataDir:     t.TempDir(),
		HostTools:   HostToolsConfig{WorkspaceRoot: t.TempDir()},
		Plugins:     policy,
		// Web access is what makes the download tool exist at all, and that tool is
		// the one whose schema once broke every turn. Leaving it off would let this
		// test pass while checking nothing that matters.
		Web: webtools.Config{Enabled: true, AllowedHosts: []string{"example.com"}},
	}
	app, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close(context.Background()) })

	// applicationTurn=true is how a conversation inside the app is assembled. With
	// false, the whole workspace plugin is filtered out and this test would pass
	// while never looking at the tool that broke.
	tools := app.pluginTools(app.toolCapabilities(), "tool-schema-session", "companion", true)
	if len(tools) == 0 {
		t.Fatal("no plugin tools were admitted; the test would check nothing")
	}
	seen := map[string]int{}
	for _, tool := range tools {
		seen[tool.Name]++
		if len(tool.Parameters) == 0 {
			t.Fatalf("%s exposes no parameter schema", tool.Name)
		}
		if err := probe.ValidateParameters(tool.Parameters); err != nil {
			t.Fatalf("%s has an unreadable parameter schema, which would break every turn: %v", tool.Name, err)
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	t.Logf("checked %d tools: %v", len(names), names)
	for name, count := range seen {
		if count > 1 {
			t.Fatalf("%s is offered %d times; a duplicate name is rejected at assembly", name, count)
		}
	}
}
