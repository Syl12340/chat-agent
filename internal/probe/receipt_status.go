package probe

// receiptStatusKind is how the host reads one job status: still pending, a
// final outcome, or a value the host does not recognise.
type receiptStatusKind int

const (
	receiptStatusPending receiptStatusKind = iota + 1
	receiptStatusTerminal
)

// receiptStatusClass is the one place that decides how a receipt status is
// interpreted. The first read, the wait refresh and the poll repetition check
// all use it, so a state the workspace really emits (for example "timed_out")
// reads the same on every path instead of looking like an unreadable receipt.
func receiptStatusClass(status string) (receiptStatusKind, bool) {
	switch status {
	case "queued", "running", "pending", "cancel_requested":
		return receiptStatusPending, true
	case "succeeded", "completed", "failed", "canceled", "cancelled", "rejected",
		"outcome_unknown", "interrupted", "timed_out", "partial", "SANDBOX_UNAVAILABLE":
		return receiptStatusTerminal, true
	}
	return 0, false
}

// receiptPending reports whether a recognised status means the job is still in flight.
func receiptPending(status string) bool {
	kind, ok := receiptStatusClass(status)
	return ok && kind == receiptStatusPending
}
