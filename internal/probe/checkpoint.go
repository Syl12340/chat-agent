package probe

import "context"

type CheckpointState string

const (
	CheckpointWaiting  CheckpointState = "WAITING_RECEIPT"
	CheckpointPlanning CheckpointState = "PLANNING"
	CheckpointApproval CheckpointState = "AWAITING_APPROVAL"
	CheckpointRemote   CheckpointState = "EXECUTING_REMOTE"
	CheckpointCompact  CheckpointState = "COMPACTING"
	CheckpointSettled  CheckpointState = "SETTLED"
)

// Checkpoint points at the durable session journal. In-flight state is tracked
// separately from the last completed step so it cannot make an unknown action
// look like a committed tool result.
type Checkpoint struct {
	State              CheckpointState `json:"state"`
	Step               int             `json:"step,omitempty"`
	HistoryIndex       int             `json:"history_index,omitempty"`
	CallID             string          `json:"call_id,omitempty"`
	WaitingTool        string          `json:"waiting_tool,omitempty"`
	StdoutOffset       int             `json:"stdout_offset,omitempty"`
	StderrOffset       int             `json:"stderr_offset,omitempty"`
	ReceiptStatus      string          `json:"receipt_status,omitempty"`
	PendingOperationID string          `json:"pending_operation_id,omitempty"`
	// Multi-job waits keep the first job in the legacy fields for old clients.
	PendingOperations []ReceiptCursor `json:"pending_operations,omitempty"`
	PendingApprovalID string          `json:"pending_approval_id,omitempty"`
	ArgumentDigest    string          `json:"argument_digest,omitempty"`
}

// ReceiptCursor identifies a scoped, read-only status query. Checkpoints never
// contain a command, terminal input, authorization or captured output.
type ReceiptCursor struct {
	Tool         string `json:"tool"`
	OperationID  string `json:"operation_id"`
	Status       string `json:"status"`
	StdoutOffset int    `json:"stdout_offset,omitempty"`
	StderrOffset int    `json:"stderr_offset,omitempty"`
}

type checkpointSinkKey struct{}

// MarkRemoteExecution lets the authenticated dispatch path attach its original
// operation ID to the current turn without making the carrier own a turn.
func MarkRemoteExecution(ctx context.Context, id string) {
	if sink, ok := ctx.Value(checkpointSinkKey{}).(func(Checkpoint)); ok {
		sink(Checkpoint{State: CheckpointRemote, CallID: ToolCallID(ctx), PendingOperationID: id})
	}
}
