package api

import (
	"context"

	"chat-agent/internal/hypercall"
	"chat-agent/internal/sqlstore"
)

// hypercallApprovalKind is the receipt kind that marks a consumed host-action
// approval.
const hypercallApprovalKind = "hypercall_approval"

// sqlReceiptStore adapts the SQLite receipt ledger to hypercall.ReceiptStore so
// a consumed approval stays consumed across a process restart.
type sqlReceiptStore struct{ db *sqlstore.DB }

func (r sqlReceiptStore) HasConsumed(ctx context.Context, actionID string) (bool, error) {
	if r.db == nil {
		return false, nil
	}
	_, ok, err := r.db.GetReceipt(ctx, hypercallApprovalKind, actionID)
	return ok, err
}

func (r sqlReceiptStore) MarkConsumed(ctx context.Context, actionID, payloadHash, note string) error {
	if r.db == nil {
		return nil
	}
	_, _, err := r.db.RecordReceipt(ctx, actionID, hypercallApprovalKind, payloadHash, note)
	return err
}

// hypercallOptions attaches the server's durable approval receipts to the
// options handed to a hypercall broker. (The launcher that constructs Brokers
// lives outside this package; it composes its options through this helper.)
func (s *Server) hypercallOptions(options hypercall.Options) hypercall.Options {
	if s.sqlite != nil {
		options.Receipts = sqlReceiptStore{db: s.sqlite}
	}
	return options
}
