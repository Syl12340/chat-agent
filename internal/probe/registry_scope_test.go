package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func catalogTool(name string, order int) Tool {
	return Tool{
		Name:        name,
		Description: name,
		Parameters:  json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		Order:       order,
		Execute: func(context.Context, json.RawMessage) (ToolResult, error) {
			return ToolResult{Output: "ok"}, nil
		},
	}
}

func manyTools(count int) []Tool {
	tools := make([]Tool, 0, count)
	for i := 0; i < count; i++ {
		tools = append(tools, catalogTool(fmt.Sprintf("tool-%02d", i), i))
	}
	return tools
}

// Installing more capabilities than one step can offer is a configuration fact, not
// a fault: the catalog holds them all and each step takes what it can.
func TestCatalogIsNotBoundedByTheStepBudget(t *testing.T) {
	tools := manyTools(MaxTools + 10)
	registry, err := NewToolRegistry(tools)
	if err != nil {
		t.Fatalf("a catalog larger than one step must still be legal: %v", err)
	}
	step := StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true}
	set, err := registry.Resolve(context.Background(), step)
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Schemas()) != MaxTools {
		t.Fatalf("one step offered %d tools, want the budget %d", len(set.Schemas()), MaxTools)
	}
	deferred := set.Deferred()
	if len(deferred) != 10 {
		t.Fatalf("deferred = %d, want the 10 that did not fit: %v", len(deferred), deferred)
	}
}

// The same request must choose the same way twice, and it must choose the
// capabilities already in use first.
func TestStepBudgetKeepsWhatTheTurnIsUsing(t *testing.T) {
	registry, err := NewToolRegistry(manyTools(MaxTools + 5))
	if err != nil {
		t.Fatal(err)
	}
	// These are the last names in catalog order, so the budget would drop them all
	// if it ignored what the turn is already using.
	step := StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true, UsedTools: []string{"tool-50", "tool-52"}}
	set, err := registry.Resolve(context.Background(), step)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, schema := range set.Schemas() {
		kept[schema.Name] = true
	}
	for _, inUse := range step.UsedTools {
		if !kept[inUse] {
			t.Fatalf("%s is in use this turn but was dropped by the budget", inUse)
		}
	}
	// Order still decides the rest, so the result is reproducible.
	fresh, err := registry.Resolve(context.Background(), StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(set.names(), ",") == strings.Join(fresh.names(), ",") {
		t.Fatal("keeping the in-use tools should change which ones survive")
	}
}

// A deferral the model cannot see is indistinguishable from a capability that does
// not exist.
func TestDeferredToolsAreNamedToTheModel(t *testing.T) {
	registry, err := NewToolRegistry(manyTools(MaxTools + 3))
	if err != nil {
		t.Fatal(err)
	}
	set, err := registry.Resolve(context.Background(), StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true})
	if err != nil {
		t.Fatal(err)
	}
	guidance := set.guidance()
	for _, name := range set.Deferred() {
		if !strings.Contains(guidance, name) {
			t.Fatalf("deferred tool %s is not named in the guidance", name)
		}
	}
	if !strings.Contains(guidance, "not offered in this turn") {
		t.Fatalf("the guidance must explain the omission: %s", guidance)
	}
}

func TestRequestedToolsAreAdmittedOnlyWhileEligible(t *testing.T) {
	ctx := context.Background()
	definitions := manyTools(MaxTools + 3)
	definitions[len(definitions)-1].Available = func(_ context.Context, step StepContext) (bool, error) {
		return step.Number < 3, nil
	}
	name := definitions[len(definitions)-1].Name
	registry, err := NewToolRegistry(definitions)
	if err != nil {
		t.Fatal(err)
	}
	step := StepContext{Number: 1, ToolsAllowed: true}
	var selected []string
	choose := func(names []string) { selected = names }
	first, err := registry.resolve(ctx, step, nil, choose)
	if err != nil {
		t.Fatal(err)
	}
	discovery, exists := first.byName[requestToolsName]
	if !exists || len(first.ordered) != MaxTools {
		t.Fatal("the request tool must fit inside the step budget")
	}
	if _, err := discovery.definition.Execute(ctx, []byte(`{"names":["not_installed"]}`)); err == nil {
		t.Fatal("the model requested an unavailable tool")
	}
	if _, err := discovery.definition.Execute(ctx, []byte(`{"names":["`+name+`"]}`)); err != nil {
		t.Fatal(err)
	}
	for _, number := range []int{2, 3} {
		step.Number = number
		next, err := registry.resolve(ctx, step, selected, choose)
		if err != nil {
			t.Fatal(err)
		}
		_, allowed := next.byName[name]
		if allowed != (number == 2) || len(next.ordered) > MaxTools {
			t.Fatalf("request bypassed eligibility or budget at step %d", number)
		}
	}
}

// Availability is a step-time question, and it receives the turn's context.
func TestAvailabilitySeesTheTurnContext(t *testing.T) {
	shell := catalogTool("shell", 0)
	shell.Available = func(_ context.Context, step StepContext) (bool, error) {
		return !step.Proactive, nil
	}
	registry, err := NewToolRegistry([]Tool{shell})
	if err != nil {
		t.Fatal(err)
	}
	admitted, err := registry.Resolve(context.Background(), StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(admitted.Schemas()) != 1 {
		t.Fatal("a person-started turn should be offered the shell")
	}
	unattended, err := registry.Resolve(context.Background(), StepContext{RoleID: "r", SessionID: "s", ToolsAllowed: true, Proactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(unattended.Schemas()) != 0 {
		t.Fatal("a host-started turn should not be offered the shell")
	}
	// An availability condition that reports unavailability is not a deferral; it is
	// a tool this step simply does not have.
	if len(unattended.Deferred()) != 0 {
		t.Fatalf("an unavailable tool is not deferred: %v", unattended.Deferred())
	}
}

// The turn records what it called so the next step can use it.
func TestAgentRemembersTheToolsItCalled(t *testing.T) {
	agent := &Agent{}
	agent.noteUsedTool("web_open")
	agent.noteUsedTool("web_read")
	agent.noteUsedTool("web_open") // once is enough
	got := agent.usedToolNames()
	if len(got) != 2 || got[0] != "web_open" || got[1] != "web_read" {
		t.Fatalf("used tools = %v", got)
	}
	// The copy must not alias the turn's record.
	got[0] = "tampered"
	if agent.usedToolNames()[0] != "web_open" {
		t.Fatal("usedToolNames must copy")
	}
}
