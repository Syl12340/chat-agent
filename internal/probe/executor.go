package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// ToolExecutor borrows DSH's guarded pipeline design (MIT), not its runtime.
// It is serial, never retries, and never abandons a running tool goroutine.
// Business handlers must forward cancellation and keep their own atomic guards.
type ToolExecutor struct {
	guards []ToolGuard
	// gate is the host's mandatory decision checkpoint. Nil disables gating, which
	// is what demo mode and tests want; it must never be nil in a deployment that
	// declares required tools.
	gate DecisionGate
	// approvals holds host-issued, single-use authorizations. It is nil unless a
	// caller wires one; nothing is authorized by default.
	approvals *ApprovalStore
}

// SetDecisionGate wires the gate. Called once during assembly, before any step runs.
func (e *ToolExecutor) SetDecisionGate(gate DecisionGate) { e.gate = gate }

func (e *ToolExecutor) Execute(ctx context.Context, set *ToolSet, call ToolCall, recorder RunRecorder, step int) (result ToolResult, recordErr error) {
	return e.execute(ctx, set, call, recorder, step, nil)
}

func (e *ToolExecutor) execute(ctx context.Context, set *ToolSet, call ToolCall, recorder RunRecorder, step int, notifyApproval func(ToolResult)) (result ToolResult, recordErr error) {
	started := time.Now()
	operationID := ""
	dispatched := false
	phase := "admission"
	var decision *DecisionRecord
	defer func() {
		if value := recover(); value != nil {
			logToolPanic(call.Function.Name, operationID, step, phase, value)
			result = toolFailure("TOOL_INTERNAL", "tool execution failed; inspect saved state before retrying")
		}
		result = normalizeToolResult(result)
		if dispatched {
			attachDecision(&result, decision)
		}
		result.CallID = call.ID
		result.DurationMS = time.Since(started).Milliseconds()
		if dispatched && recorder != nil {
			defer func() {
				if value := recover(); value != nil {
					logToolPanic(call.Function.Name, operationID, step, "settlement", value)
					recordErr = recordingError("tool finish", errors.New("tool settlement panicked"))
				}
			}()
			if err := recorder.ToolFinished(context.WithoutCancel(ctx), step, call, operationID, result); err != nil {
				recordErr = recordingError("tool finish", err)
			} else if len(result.Output) > 4096 && spoolToolOutput(call.Function.Name) {
				if _, ok := recorder.(ToolOutputReader); ok {
					result.outputRef = operationID
				}
			}
		}
	}()
	if err := ctx.Err(); err != nil {
		return toolFailure("TOOL_CANCELED", "tool canceled before dispatch"), nil
	}
	tool, ok := set.byName[call.Function.Name]
	if !ok {
		return toolFailure("UNKNOWN_TOOL", "tool is not explicitly allowed for this step"), nil
	}
	value, err := decodeArguments([]byte(call.Function.Arguments))
	if err == nil {
		err = tool.schema.validate(value)
	}
	if err != nil {
		return toolFailure("INVALID_ARGUMENTS", err.Error()), nil
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return toolFailure("INVALID_ARGUMENTS", "invalid tool arguments"), nil
	}
	if tool.definition.Validate != nil {
		if err := tool.definition.Validate(append(json.RawMessage(nil), canonical...)); err != nil {
			return toolFailure("INVALID_ARGUMENTS", err.Error()), nil
		}
	}
	invocation := ToolExecution{Step: set.step, CallID: call.ID, Name: call.Function.Name, Arguments: canonical, interactiveApproval: notifyApproval != nil}
	if err := e.checkGuards(ctx, tool.definition, invocation); err != nil {
		return toolFailure("TOOL_DENIED", err.Error()), nil
	}
	if ctx.Err() != nil {
		return toolFailure("TOOL_CANCELED", "tool canceled before dispatch"), nil
	}
	// The gate sits after every static check and before the durable start record:
	// a refusal must leave no trace of a dispatched call, and it must not be
	// skippable by the model's own judgement.
	decision, decisionErr := e.gateDecision(ctx, invocation, tool.definition)
	if decisionErr != nil {
		code := "DECISION_REFUSED"
		if errors.Is(decisionErr, ErrNeedsApproval) {
			code = "DECISION_NEEDS_APPROVAL"
		}
		failure := toolFailure(code, decisionErr.Error())
		attachDecision(&failure, decision)
		// The call never dispatched, so no tool.finished event will carry the
		// decision. Record it directly, or a refusal leaves no audit trail.
		if record, ok := recorder.(DecisionRecorder); ok && decision != nil {
			_ = record.DecisionEvaluated(context.WithoutCancel(ctx), step, call, decision)
		}
		if code != "DECISION_NEEDS_APPROVAL" || notifyApproval == nil || decision == nil || decision.Approval == nil {
			return failure, nil
		}
		wait, stop := context.WithTimeout(ctx, 90*time.Second)
		defer stop()
		id, err := e.approvals.wait(wait, invocation, *decision.Approval, func(request ApprovalRequest) {
			pending := *decision
			pending.Approval = &request
			failure.Decision = &pending
			notifyApproval(failure)
		})
		if errors.Is(err, ErrApprovalRejected) {
			decision.Outcome, decision.ApprovalID, decision.Approval = "user_denied", id, nil
			result := toolFailure("APPROVAL_DENIED", err.Error())
			attachDecision(&result, decision)
			if record, ok := recorder.(DecisionRecorder); ok {
				_ = record.DecisionEvaluated(context.WithoutCancel(ctx), step, call, decision)
			}
			return result, nil
		}
		if err != nil {
			return toolFailure("APPROVAL_EXPIRED", "确认已结束，工具未执行"), nil
		}
		if err := e.checkGuards(ctx, tool.definition, invocation); err != nil {
			return toolFailure("TOOL_DENIED", err.Error()), nil
		}
		if ctx.Err() != nil {
			return toolFailure("TOOL_CANCELED", "tool canceled before dispatch"), nil
		}
		decision.Outcome, decision.ApprovalID, decision.Approval = "user_override", id, nil
	}
	if recorder != nil {
		operationID, err = recorder.ToolStarted(ctx, step, call, canonical, tool.definition.Receipt)
		if err != nil {
			return toolFailure("RUNTIME_RECORDING", "tool was not dispatched because its durable start record failed"), recordingError("tool start", err)
		}
	}
	dispatched = true
	phase = "execution"
	execCtx := ToolContext(ctx, set.step.SessionID, set.step.RoleID, call.ID, operationID)
	if monitor, ok := ctx.Value(monitorKey{}).(receiptMonitor); ok {
		monitor.parent = execCtx
		monitor.limit = tool.definition.Timeout
		monitor.authorized = func(c context.Context) error { return e.checkGuards(c, tool.definition, invocation) }
		execCtx = context.WithValue(execCtx, monitorKey{}, monitor)
	}
	cancel := func() {}
	if tool.definition.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(execCtx, tool.definition.Timeout)
	}
	defer cancel()
	watchCtx := execCtx
	if monitor, ok := execCtx.Value(monitorKey{}).(receiptMonitor); ok {
		watchCtx = monitor.parent
	}
	stopWatch := context.AfterFunc(watchCtx, func() {
		log.Printf("tool execution context ended tool=%q operation=%q step=%d elapsed_ms=%d reason=%v",
			boundToolText(call.Function.Name, 128), operationID, step, time.Since(started).Milliseconds(), watchCtx.Err())
	})
	defer stopWatch()
	result, err = tool.definition.Execute(execCtx, canonical)
	if err != nil {
		code := "TOOL_FAILED"
		if errors.Is(err, context.DeadlineExceeded) {
			code = "TOOL_TIMEOUT"
		} else if errors.Is(err, context.Canceled) {
			code = "TOOL_CANCELED"
		}
		result = toolFailure(code, err.Error())
	}
	// A committed successful write stays successful even if cancellation raced
	// its return. Do not pretend it was rolled back or invite an automatic retry.
	return result, nil
}

// Keep the type and symbolic call stack in the operator log. Panic payloads
// and arguments can contain credentials, request bodies or user files.
func logToolPanic(tool, operation string, step int, phase string, value any) {
	var pcs [16]uintptr
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
	var stack []string
	for {
		frame, more := frames.Next()
		if frame.Function != "" {
			stack = append(stack, fmt.Sprintf("%s:%d", frame.Function, frame.Line))
		}
		if !more {
			break
		}
	}
	log.Printf("tool panic tool=%q operation=%q step=%d phase=%s type=%T stack=%q",
		boundToolText(tool, 128), operation, step, phase, value, strings.Join(stack, " <- "))
}

func (e *ToolExecutor) checkGuards(ctx context.Context, tool Tool, invocation ToolExecution) error {
	guards := append(append([]ToolGuard(nil), e.guards...), tool.Guard)
	for _, guard := range guards {
		if guard != nil {
			copy := invocation
			copy.Arguments = append(json.RawMessage(nil), invocation.Arguments...)
			if err := guard(ctx, copy); err != nil {
				return err
			}
		}
	}
	return nil
}

func toolFailure(code, message string) ToolResult { return ToolResult{Error: message, Code: code} }

func normalizeToolResult(r ToolResult) ToolResult {
	if r.Error != "" {
		if r.Code == "" {
			r.Code = "TOOL_FAILED"
		}
		r.Error = boundToolText(r.Error, 4096)
		r.Output = ""
		r.Value = nil
		return r
	}
	if len(r.Value) > 0 && !json.Valid(r.Value) {
		return toolFailure("INVALID_TOOL_RESULT", "tool returned invalid structured data; inspect saved state before retrying")
	}
	if len(r.Value) == 0 {
		if json.Valid([]byte(r.Output)) {
			r.Value = append(json.RawMessage(nil), r.Output...)
		} else {
			r.Value, _ = json.Marshal(r.Output)
		}
	} else {
		r.Value = append(json.RawMessage(nil), r.Value...)
		if r.Output == "" {
			r.Output = string(r.Value)
		}
	}
	const maxOutput = 32 << 10
	if len(r.Output) > maxOutput {
		r.Output = boundToolText(r.Output, maxOutput) + "\n[Tool completed; result text truncated. Read specific records if needed.]"
		r.Truncated = true
	}
	if len(r.Value) > 256<<10 {
		r.Value = nil
		r.Truncated = true
	}
	return r
}

func boundToolText(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func (r ToolResult) modelContent() string {
	if r.Error != "" {
		return "Error: [" + r.Code + "] " + r.Error
	}
	if r.outputRef != "" {
		end := len(r.Output) - 900
		for !utf8.RuneStart(r.Output[end]) {
			end++
		}
		return boundToolText(r.Output, 1900) + "\n[Long output saved. Use read_tool_output with operation_id " + r.outputRef + " and a byte offset to read more.]\n" + r.Output[end:]
	}
	return r.Output
}
