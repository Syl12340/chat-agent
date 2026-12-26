package api

import (
	"encoding/json"
	"strings"
	"time"

	"chat-agent/internal/presentation"
	"chat-agent/internal/probe"
	"chat-agent/internal/storage"
	"chat-agent/internal/turns"
)

func startToolView(event probe.Event) turns.ToolEvent {
	call := event.ToolCall
	arguments := truncate(call.Function.Arguments, 512)
	if call.Function.Name == "workspace_shell" {
		// Show every executable character in the approval card. Canonical JSON
		// avoids retaining arbitrary whitespace or repeated keys from the model.
		var shellArgs struct {
			Workspace  string `json:"workspace"`
			Action     string `json:"action,omitempty"`
			Operation  string `json:"operation_id,omitempty"`
			Command    string `json:"command,omitempty"`
			Cwd        string `json:"cwd,omitempty"`
			Mode       string `json:"mode,omitempty"`
			Background bool   `json:"background,omitempty"`
		}
		if json.Unmarshal([]byte(call.Function.Arguments), &shellArgs) == nil && len(shellArgs.Command) <= 4096 && len(shellArgs.Cwd) <= 1024 {
			if encoded, err := json.Marshal(shellArgs); err == nil {
				arguments = string(encoded)
			}
		}
	}
	return turns.ToolEvent{
		ID:   call.ID,
		Name: call.Function.Name,
		// Keep a bounded copy of the arguments. Without them the card can say
		// which tool ran but not what it was asked to do, which is the half a
		// reader needs to judge the result.
		Arguments: arguments,
		View:      event.ToolView,
		Status:    "running",
	}
}

// truncate shortens by bytes and marks the cut, so a long argument list cannot
// push the rest of the record out of the retention window.
func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "") + "…"
}

func finishToolView(tool *turns.ToolEvent, result *probe.ToolResult, elapsed time.Duration) {
	ms := elapsed.Milliseconds()
	tool.ElapsedMS = &ms
	tool.Status = "completed"
	tool.Output = result.Output
	if len(tool.Output) > 4096 {
		tool.Output = strings.ToValidUTF8(tool.Output[:4096], "") + "…"
	}
	tool.Error = result.Error
	tool.Approval = nil
	if result.Decision != nil && result.Decision.ApprovalID != "" {
		label, tone := "本次已授权", "muted"
		if result.Decision.Outcome == "user_denied" {
			label, tone = "已拒绝", "warning"
		}
		receipt := &presentation.View{Protocol: presentation.Protocol, Version: presentation.Version,
			Surface: presentation.ToolCard, ID: "approval_receipt", Fallback: label,
			Root: presentation.Node{Type: "text", ID: result.Decision.ApprovalID, Text: label, Tone: tone}}
		if presentation.Validate(receipt) == nil {
			view := probe.ToolView{}
			if tool.View != nil {
				view = *tool.View
			}
			view.Presentation = receipt
			tool.View = &view
		}
	}
	if result.Error != "" {
		tool.Status = "unfinished"
	}
	if tool.Name == "workspace_shell" || tool.Name == "web_exec" || tool.Name == "web_script" {
		var outcome struct {
			Status      string `json:"status"`
			OperationID string `json:"operation_id"`
		}
		if result.Error == "" && json.Unmarshal([]byte(result.Output), &outcome) == nil {
			// Long output previews may be truncated in the middle of JSON.
			// Retain the scoped handle separately for the operation viewer.
			if storage.ValidID(outcome.OperationID) && (tool.Name == "workspace_shell" || tool.Name == "web_script") {
				tool.OperationID = outcome.OperationID
			}
			switch outcome.Status {
			case "running", "queued", "pending", "cancel_requested":
				tool.Status = "background"
			case "failed", "partial", "canceled", "cancelled", "timed_out", "outcome_unknown", "SANDBOX_UNAVAILABLE":
				tool.Status = "unfinished"
			}
		}
	}
	if result.Error == "" {
		// Asynchronous submissions are not done when they return: the durable
		// job reference says what was started and what was last confirmed.
		var job struct {
			JobID       string `json:"job_id"`
			OperationID string `json:"operation_id"`
			Status      string `json:"status"`
		}
		if json.Unmarshal([]byte(result.Output), &job) == nil && job.Status != "" {
			switch tool.Name {
			case "image_generate", "image_edit", "image_status", "image_cancel":
				if storage.ValidID(job.JobID) {
					tool.JobKind, tool.JobID, tool.JobStatus = "image", job.JobID, job.Status
					switch job.Status {
					case "queued", "pending", "running", "cancel_requested":
						tool.Status = "background"
					case "failed", "canceled", "unknown", "discarded":
						tool.Status = "unfinished"
					}
				}
			case "local_job_start", "local_job_status":
				if storage.ValidID(job.OperationID) {
					tool.JobKind, tool.JobID, tool.JobStatus = "local_job", job.OperationID, job.Status
					tool.OperationID = job.OperationID
					switch job.Status {
					case "queued", "pending", "running", "cancel_requested":
						tool.Status = "background"
					case "completed", "succeeded":
						tool.Status = "completed"
					default:
						tool.Status = "unfinished"
					}
				}
			}
		}
	}
	if result.Code == "DECISION_NEEDS_APPROVAL" && result.Decision != nil && result.Decision.Approval != nil {
		tool.Status = "approval_required"
		approval := *result.Decision.Approval
		tool.Approval = &approval
	}
}
