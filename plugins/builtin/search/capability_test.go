package search

import (
	"context"
	"encoding/json"
	"testing"

	"chat-agent/internal/pluginapi"
	"chat-agent/internal/probe"
)

// This file proves the capability-discovery path with the real registry: a turn that
// starts with neither an address nor a web call may search, and the next step of the
// same turn is offered the page-reading tools.
//
// The conversion below mirrors internal/api/plugin_tools.go, which is the one place
// the host turns a plugin's per-step condition into something the registry can call.
// Keeping the mirror in a test is what makes the claim checkable without a model: if
// the host conversions ever disagree, this test stops matching the host.
func probeTools(t *testing.T, plugin *Plugin) []probe.Tool {
	t.Helper()
	loader := pluginapi.NewLoader()
	loader.Add(plugin)
	catalog, err := loader.Load()
	if err != nil {
		t.Fatal(err)
	}
	definitions := make([]probe.Tool, 0, len(catalog.Tools()))
	for _, entry := range catalog.Tools() {
		tool := entry.Tool
		definition := probe.Tool{
			Name:        tool.Name,
			Description: tool.Description,
			Usage:       tool.Usage,
			Kind:        tool.Kind,
			Order:       tool.Order,
			Parameters:  tool.Parameters,
			Available: func(_ context.Context, step probe.StepContext) (bool, error) {
				if tool.Available == nil {
					return true, nil
				}
				return tool.Available(pluginapi.TurnFacts{
					RoleID:      step.RoleID,
					SessionID:   step.SessionID,
					Number:      step.Number,
					UsedTools:   step.UsedTools,
					ContainsURL: step.ContainsURL,
				}), nil
			},
			Execute: func(ctx context.Context, data json.RawMessage) (probe.ToolResult, error) {
				result, err := tool.Handler(ctx, data)
				if err != nil {
					return probe.ToolResult{}, err
				}
				return probe.ToolResult{Output: result.Output, Value: result.Data}, nil
			},
		}
		definitions = append(definitions, definition)
	}
	return definitions
}

func offered(t *testing.T, registry *probe.ToolRegistry, step probe.StepContext) map[string]bool {
	t.Helper()
	set, err := registry.Resolve(context.Background(), step)
	if err != nil {
		t.Fatalf("resolve step %d: %v", step.Number, err)
	}
	names := map[string]bool{}
	for _, schema := range set.Schemas() {
		names[schema.Name] = true
	}
	return names
}

func TestSearchOpensTheReadingGroupOnTheNextStep(t *testing.T) {
	plugin := configuredPlugin(t)
	registry, err := probe.NewToolRegistry(probeTools(t, plugin))
	if err != nil {
		t.Fatalf("the plugin's tools must form a valid registry: %v", err)
	}
	reading := []string{"web_fetch", "web_open", "web_read"}

	// Step one: a person asked a question and gave no address. Search is the only way
	// in, and it has to be there or the capability is unreachable without a link.
	first := offered(t, registry, probe.StepContext{SessionID: "s", RoleID: "r", Number: 1, ToolsAllowed: true})
	if !first["web_search"] {
		t.Fatalf("web_search must be offered to a turn with no address: %v", first)
	}
	for _, name := range reading {
		if first[name] {
			t.Fatalf("%s must not be offered before any web tool ran: %v", name, first)
		}
	}

	// Step two: the search ran. The work has started, so the rest of the group opens
	// for the remainder of the turn instead of the model having to ask the person to
	// narrow the task.
	second := offered(t, registry, probe.StepContext{SessionID: "s", RoleID: "r", Number: 2, ToolsAllowed: true, UsedTools: []string{"web_search"}})
	for _, name := range reading {
		if !second[name] {
			t.Fatalf("after a search, %s must be offered on the next step: %v", name, second)
		}
	}
	if !second["web_search"] {
		t.Fatalf("searching must not remove the search tool: %v", second)
	}

	// An address in what the person said is the other fact that opens the group, and
	// it must work without a prior call.
	byAddress := offered(t, registry, probe.StepContext{SessionID: "s", RoleID: "r", Number: 1, ToolsAllowed: true, ContainsURL: true})
	for _, name := range reading {
		if !byAddress[name] {
			t.Fatalf("an address in the message must open %s: %v", name, byAddress)
		}
	}
}

// The hint in the tool result must name exactly what the registry offers, or it is
// just prose the model cannot rely on.
func TestReadingToolsMatchTheManifest(t *testing.T) {
	plugin := configuredPlugin(t)
	hinted := plugin.readingTools()
	registry, err := probe.NewToolRegistry(probeTools(t, plugin))
	if err != nil {
		t.Fatal(err)
	}
	step := probe.StepContext{SessionID: "s", RoleID: "r", Number: 2, ToolsAllowed: true, UsedTools: []string{"web_search"}}
	names := offered(t, registry, step)
	for _, name := range hinted {
		if !names[name] {
			t.Fatalf("the payload promises %s but the step does not offer it", name)
		}
	}
	if len(hinted) != 3 {
		t.Fatalf("reading tools = %v", hinted)
	}
}
