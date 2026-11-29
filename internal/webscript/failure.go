package webscript

import (
	"context"
	"errors"
	"fmt"

	"chat-agent/internal/webtools"
)

// A plan fails in stages that call for different next moves: a bad plan is a
// mistake in the script, a refused destination is a boundary, a page that needs
// rendering needs a backend this host does not have. Reusing webtools' stage and
// code vocabulary for the network half is the point of requirement 7: static HTTP
// today and a browser worker tomorrow must be indistinguishable to the caller, so
// the codes are the same constants rather than a parallel set.
const (
	// StageScript is a mistake in the plan itself.
	StageScript = "script"
	// StageWorkspace is an approved-workspace file operation.
	StageWorkspace = "workspace"
	// StageBudget is the step, fetch, time or output allowance.
	StageBudget = "budget"
	// StageBackend is a backend this host does not offer.
	StageBackend = "backend"
	// StageOperation is the operation registry: unknown, cancelled, conflicted.
	StageOperation = "operation"
)

// Codes that the web tool family does not already own.
const (
	CodeInvalidRequest     = "INVALID_REQUEST"
	CodeInvalidStep        = "INVALID_STEP"
	CodeUnknownOp          = "UNKNOWN_OP"
	CodeUnknownRef         = "UNKNOWN_REF"
	CodeStaleRef           = "STALE_REF"
	CodeBudgetExhausted    = "BUDGET_EXHAUSTED"
	CodeOutcomeUnknown     = "OUTCOME_UNKNOWN"
	CodeBrowserUnavailable = "BROWSER_UNAVAILABLE"
	CodeWorkspacePath      = "WORKSPACE_PATH"
	CodeWorkspaceMissing   = "WORKSPACE_FILE_MISSING"
	CodeExportExists       = "EXPORT_EXISTS"
	CodeExportTooLarge     = "EXPORT_TOO_LARGE"
	CodeExportFailed       = "EXPORT_FAILED"
	CodeOperationUnknown   = "OPERATION_UNKNOWN"
	CodeOperationConflict  = "OPERATION_CONFLICT"
	CodeOperationCancelled = "OPERATION_CANCELLED"
	CodeStateInvalid       = "STATE_INVALID"
	CodeUnsupportedValue   = "UNSUPPORTED_VALUE"
)

// Failure is the one error shape this environment returns. It mirrors
// webtools.Failure so a caller can branch on code without knowing which layer
// answered, and adds the plan position that a bare network failure cannot carry.
type Failure struct {
	Stage      string `json:"stage"`
	Code       string `json:"code"`
	Message    string `json:"message"`
	Retryable  bool   `json:"retryable"`
	RetryAfter int    `json:"retry_after_seconds,omitempty"`
	Status     int    `json:"http_status,omitempty"`
	Host       string `json:"host,omitempty"`
	// Step is the 1-based position in the plan and Alias its name, so a nine-step
	// plan that failed at step five says which step instead of "the plan failed".
	Step  int    `json:"step,omitempty"`
	Alias string `json:"step_alias,omitempty"`
	Op    string `json:"op,omitempty"`
}

func (f *Failure) Error() string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("%s [%s]", f.Message, f.Code)
}

func failure(stage, code, message string) *Failure {
	return &Failure{Stage: stage, Code: code, Message: message}
}

// fromWeb maps a webtools failure into this envelope without losing stage, code,
// retryability or the server's wait instruction.
func fromWeb(err error) *Failure {
	var web *webtools.Failure
	if errors.As(err, &web) {
		out := &Failure{
			Stage:      web.Stage,
			Code:       web.Code,
			Message:    web.Message,
			Retryable:  web.Retryable,
			RetryAfter: web.RetryAfter,
			Status:     web.Status,
			Host:       web.Host,
		}
		if out.Code == "" {
			out.Code = webtools.CodeUnknown
		}
		if out.Stage == "" {
			out.Stage = webtools.StageTransport
		}
		return out
	}
	return nil
}

// classify turns any error from the host into the envelope shape. Order matters:
// a cancelled call is not a network problem even when the transport reports one,
// and an already-classified failure must keep its code.
func classify(err error) *Failure {
	if err == nil {
		return nil
	}
	var own *Failure
	if errors.As(err, &own) {
		return own
	}
	if web := fromWeb(err); web != nil {
		return web
	}
	if errors.Is(err, context.Canceled) {
		return failure(StageOperation, CodeOutcomeUnknown, "the call ended before the plan finished; query the operation by id before running it again")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &Failure{Stage: StageBudget, Code: CodeBudgetExhausted, Message: "the plan did not finish inside its time budget; split it into smaller calls", Retryable: true}
	}
	return failure(StageScript, webtools.CodeUnknown, err.Error())
}
