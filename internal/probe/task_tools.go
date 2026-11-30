package probe

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

func (a *Agent) taskPlanTool() Tool {
	return Tool{
		Name: "update_task_plan", Order: 25, Kind: "edit",
		Description: "Save the current task's Markdown plan: goal, completed steps, checked results and next steps. Keep it current on long tasks. Do not store credentials.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"status_md":{"type":"string","minLength":1,"maxLength":2000}},"required":["status_md"],"additionalProperties":false}`),
		Available: func(_ context.Context, step StepContext) (bool, error) {
			return !step.Proactive && (step.Number >= 2 || a.taskPlan != ""), nil
		},
		Execute: func(_ context.Context, raw json.RawMessage) (ToolResult, error) {
			var args struct {
				Plan string `json:"status_md"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return ToolResult{}, err
			}
			a.taskPlan = boundToolText(strings.TrimSpace(args.Plan), 8<<10)
			return ToolResult{Output: "Task plan updated. The next successful step checkpoint saves it with this conversation."}, nil
		},
	}
}

// ToolOutputReader only opens a receipt belonging to the current recorded
// attempt. The model receives an opaque operation ID, never a server path.
type ToolOutputReader interface {
	ReadToolOutput(context.Context, string) (string, error)
}

func spoolToolOutput(name string) bool {
	switch name {
	case "workspace_shell", "workspace_read", "workspace_search", "courseware_read", "web_fetch", "web_read":
		return true
	}
	return false
}

func outputTool(reader ToolOutputReader) Tool {
	return Tool{
		Name: "read_tool_output", Order: 30, Kind: "read",
		Description: "Read a bounded byte range of a large tool result saved in this attempt. Use the operation ID from the result.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string","maxLength":128},"offset":{"type":"integer","minimum":0,"maximum":262144}},"required":["operation_id","offset"],"additionalProperties":false}`),
		Available: func(_ context.Context, step StepContext) (bool, error) {
			return step.Number > 0 && !step.Proactive, nil
		},
		Execute: func(ctx context.Context, raw json.RawMessage) (ToolResult, error) {
			var args struct {
				ID     string `json:"operation_id"`
				Offset int    `json:"offset"`
			}
			if err := json.Unmarshal(raw, &args); err != nil {
				return ToolResult{}, err
			}
			output, err := reader.ReadToolOutput(ctx, args.ID)
			if err != nil {
				return ToolResult{}, err
			}
			start := min(args.Offset, len(output))
			for start < len(output) && !utf8.RuneStart(output[start]) {
				start++
			}
			chunk := boundToolText(output[start:], 2300)
			response, err := json.Marshal(map[string]any{"output": chunk, "next_offset": start + len(chunk), "total_bytes": len(output)})
			return ToolResult{Output: string(response)}, err
		},
	}
}
