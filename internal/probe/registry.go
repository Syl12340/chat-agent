package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Registry/step admission follows DeepSeek Harness (MIT), independently
// implemented in Go. See THIRD_PARTY_NOTICES.md for the pinned upstream source.
// Only ToolSchema crosses the model boundary. Everything else is host-owned.
type ToolSchema struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Tool struct {
	Name        string                                        `json:"name"`
	Description string                                        `json:"description"`
	Parameters  json.RawMessage                               `json:"parameters"`
	Usage       string                                        `json:"-"`
	Prompt      string                                        `json:"-"`
	Kind        string                                        `json:"-"`
	Present     func(json.RawMessage) (title, summary string) `json:"-"`
	Order       int                                           `json:"-"`
	Timeout     time.Duration                                 `json:"-"`
	// PollIDField identifies a read-only status lookup. RequireStatusAction
	// limits it to action=status in tools that also dispatch work.
	PollIDField         string                                           `json:"-"`
	RequireStatusAction bool                                             `json:"-"`
	Available           func(context.Context, StepContext) (bool, error) `json:"-"`
	Validate            func(json.RawMessage) error                      `json:"-"`
	Guard               ToolGuard                                        `json:"-"`
	Receipt             ReceiptCapability                                `json:"-"`
	// ApprovalRequired forces a host-issued, single-use ticket even when an
	// independent decision service considers the call safe.
	ApprovalRequired bool `json:"-"`
	// ApprovalWhen asks for a ticket only for some arguments, and returns the reason
	// the person will read. An empty string means this particular call needs no
	// confirmation. It exists because a capability that is normally allowed can still
	// be asked to do something wider, and the model cannot decide that by itself:
	// repeating the current level costs nothing, reaching for more always asks. A
	// model argument can never satisfy either field.
	ApprovalWhen func(json.RawMessage) string `json:"-"`
	// Decision is the host's requirement, not a suggestion: the executor enforces
	// it even when the model never asks. Empty means DecisionNever.
	Decision DecisionRequirement `json:"-"`
	// Risk describes the cost of a wrong or failed call. Metadata only.
	Risk    RiskLevel                                                  `json:"-"`
	Execute func(context.Context, json.RawMessage) (ToolResult, error) `json:"-"`
}

type ToolExecution struct {
	Step                StepContext
	CallID              string
	Name                string
	Arguments           json.RawMessage
	interactiveApproval bool
}

type ToolGuard func(context.Context, ToolExecution) error

func externalToolResult(name string) bool {
	switch name {
	case "web_search", "web_fetch", "web_open", "web_read", "web_exec", "web_script", "literature_search", "literature_read", "courseware_read":
		return true
	}
	return false
}

// This allowlist is deliberately closed. A new tool must be reviewed before
// outside content can flow to it, even if its plugin presents it as a read.
func admissibleWithExternalContent(name string) bool {
	switch name {
	case "get_current_time", "memory_search", "skill_load", "todo_list", "reminder_list",
		"web_search", "web_fetch", "web_open", "web_read", "web_script", "courseware_list", "courseware_read",
		"literature_search", "literature_read",
		"workspace_env", "workspace_list", "workspace_read", "workspace_search", "workspace_batch_inspect",
		"local_job_status", "present_card", "study_surface_save",
		"image_health", "image_status", "decide", "read_tool_output", "update_task_plan", requestToolsName:
		return true
	}
	return false
}

type registeredTool struct {
	definition Tool
	schema     *parameterSchema
}

type ToolRegistry struct{ tools []registeredTool }

// ToolSet is a step-owned admission snapshot shared by the assembler and
// executor. Its maps and definitions are private; callers only get copies.
type ToolSet struct {
	step     StepContext
	ordered  []registeredTool
	byName   map[string]registeredTool
	deferred []string
}

// MaxTools bounds the tools offered to one step, not the number of capabilities a
// deployment may install. Selection quality falls as the list grows, which is a
// statement about one request; a catalog that grows past it is not a fault.
//
// It used to be checked in NewToolRegistry, so one more installed capability failed
// the assembly of every conversation at once, including "how is the server doing".
// The limit now applies where it belongs: Resolve keeps at most MaxTools of the
// tools that are available to this step, and reports the ones it left out.
const MaxTools = 48

// ErrTooManyTools is kept for callers that recognized the old registry refusal.
// A catalog is no longer rejected for its size; a step that cannot fit its
// available tools is reported on the ToolSet instead.
var ErrTooManyTools = errors.New("too many tools")

const requestToolsName = "request_tools"

func NewToolRegistry(definitions []Tool) (*ToolRegistry, error) {
	r := &ToolRegistry{}
	names := map[string]bool{}
	for _, tool := range definitions {
		if tool.Receipt == "" {
			tool.Receipt = ReceiptNone
		}
		if tool.Decision != "" && !tool.Decision.Valid() {
			return nil, fmt.Errorf("tool %s has an unknown decision requirement %q", tool.Name, tool.Decision)
		}
		if !tool.Risk.Valid() {
			return nil, fmt.Errorf("tool %s has an unknown risk level %q", tool.Name, tool.Risk)
		}
		if tool.Name == "" || tool.Name == requestToolsName || tool.Execute == nil || tool.Timeout < 0 || names[tool.Name] || tool.Receipt != ReceiptNone && tool.Receipt != ReceiptAtomic {
			return nil, errors.New("invalid or duplicate tool definition")
		}
		schema, err := parseParameterSchema(tool.Parameters)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", tool.Name, err)
		}
		tool.Parameters = append(json.RawMessage(nil), tool.Parameters...)
		r.tools = append(r.tools, registeredTool{tool, schema})
		names[tool.Name] = true
	}
	sort.Slice(r.tools, func(i, j int) bool {
		a, b := r.tools[i].definition, r.tools[j].definition
		if a.Order == b.Order {
			return a.Name < b.Name
		}
		return a.Order < b.Order
	})
	return r, nil
}

func (r *ToolRegistry) Resolve(ctx context.Context, step StepContext) (*ToolSet, error) {
	return r.resolve(ctx, step, nil, nil)
}

func (r *ToolRegistry) resolve(ctx context.Context, step StepContext, requested []string, request func([]string)) (*ToolSet, error) {
	set := &ToolSet{step: step, byName: map[string]registeredTool{}}
	if !step.ToolsAllowed {
		return set, ctx.Err()
	}
	admitted := make([]registeredTool, 0, len(r.tools))
	for _, tool := range r.tools {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if step.ExternalContent && (!admissibleWithExternalContent(tool.definition.Name) || tool.definition.Name == "study_surface_save" && !tool.definition.ApprovalRequired) {
			continue
		}
		if tool.definition.Available != nil {
			ok, err := toolAvailable(ctx, step, tool.definition)
			if err != nil {
				return nil, fmt.Errorf("tool availability failed: %s", tool.definition.Name)
			}
			if !ok {
				continue
			}
		}
		admitted = append(admitted, tool)
	}
	// A step that cannot hold everything available has to choose, and the same
	// request has to choose the same way twice. Tools already called in this turn
	// keep their place; the rest is taken in catalog order. Anything left out is
	// recorded and reported, because a capability that quietly disappears is
	// indistinguishable to the model from one that was never installed.
	if len(admitted) > MaxTools {
		limit := MaxTools
		if request != nil && !step.Proactive {
			limit--
		}
		eligible := make(map[string]bool, len(admitted))
		for _, tool := range admitted {
			eligible[tool.definition.Name] = true
		}
		keep := make(map[string]bool, limit)
		for _, names := range [][]string{requested, step.UsedTools} {
			for _, name := range names {
				if eligible[name] && len(keep) < limit {
					keep[name] = true
				}
			}
		}
		for _, tool := range admitted {
			if len(keep) >= limit {
				break
			}
			keep[tool.definition.Name] = true
		}
		kept := make([]registeredTool, 0, MaxTools)
		for _, tool := range admitted {
			if keep[tool.definition.Name] {
				kept = append(kept, tool)
				continue
			}
			set.deferred = append(set.deferred, tool.definition.Name)
		}
		if limit < MaxTools {
			discovery, err := toolRequest(set.deferred, request)
			if err != nil {
				return nil, err
			}
			kept = append(kept, discovery)
		}
		admitted = kept
	}
	set.ordered = admitted
	for _, tool := range admitted {
		set.byName[tool.definition.Name] = tool
	}
	return set, nil
}

func toolAvailable(ctx context.Context, step StepContext, tool Tool) (available bool, err error) {
	defer func() {
		if value := recover(); value != nil {
			logToolPanic(tool.Name, "", step.Number, "availability", value)
			err = errors.New("tool availability callback failed")
		}
	}()
	return tool.Available(ctx, step)
}

func toolRequest(deferred []string, request func([]string)) (registeredTool, error) {
	raw := json.RawMessage(`{"type":"object","properties":{"names":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":6}},"required":["names"],"additionalProperties":false}`)
	schema, err := parseParameterSchema(raw)
	if err != nil {
		return registeredTool{}, err
	}
	allowed := make(map[string]bool, len(deferred))
	for _, name := range deferred {
		allowed[name] = true
	}
	return registeredTool{schema: schema, definition: Tool{
		Name: requestToolsName, Description: "Request up to six currently available tools omitted from this step because of the tool budget.",
		Parameters: raw, Receipt: ReceiptNone,
		Execute: func(ctx context.Context, input json.RawMessage) (ToolResult, error) {
			var args struct {
				Names []string `json:"names"`
			}
			if err := json.Unmarshal(input, &args); err != nil {
				return ToolResult{}, err
			}
			seen := map[string]bool{}
			for _, name := range args.Names {
				if !allowed[name] || seen[name] {
					return ToolResult{}, errors.New("request distinct tools from the current deferred list")
				}
				seen[name] = true
			}
			if err := ctx.Err(); err != nil {
				return ToolResult{}, err
			}
			request(args.Names)
			return ToolResult{Output: "Requested for the next step, subject to its normal checks: " + strings.Join(args.Names, ", ")}, nil
		},
	}}, nil
}

// Deferred names the available tools this step could not offer, in catalog order.
//
// The executor refuses a call to anything in here - it was never declared - but the
// model is told, so the absence reads as a budget rather than a missing capability.
func (s *ToolSet) Deferred() []string {
	return append([]string(nil), s.deferred...)
}

func (s *ToolSet) Schemas() []ToolSchema {
	out := make([]ToolSchema, 0, len(s.ordered))
	for _, t := range s.ordered {
		d := t.definition
		out = append(out, ToolSchema{Name: d.Name, Description: d.Description, Parameters: append(json.RawMessage(nil), d.Parameters...)})
	}
	return out
}

func (s *ToolSet) guidance() string {
	if len(s.ordered) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## How to use these tools\nCall a tool only when its result changes the reply; ordinary conversation needs none. Never claim a write succeeded before its result says so, and never repeat a completed call with the same arguments.\n")
	for _, t := range s.ordered {
		d := t.definition
		if d.Usage != "" {
			fmt.Fprintf(&b, "- %s — %s\n", d.Name, d.Usage)
		}
	}
	if len(s.deferred) > 0 {
		// Naming them is the point: the model should read this as "not this turn"
		// and say so, not conclude the deployment has no such capability.
		fmt.Fprintf(&b, "\nAvailable but not offered in this turn's current step because of the tool budget: %s. ", strings.Join(s.deferred, ", "))
		if _, ok := s.byName[requestToolsName]; ok {
			b.WriteString("Use request_tools for the needed names; call them only after the host offers them on a later step.\n")
		} else {
			b.WriteString("Ask the person to narrow the task if a deferred tool is essential.\n")
		}
	}
	return b.String()
}

func (s *ToolSet) names() []string {
	names := make([]string, 0, len(s.ordered))
	for _, t := range s.ordered {
		names = append(names, t.definition.Name)
	}
	return names
}
