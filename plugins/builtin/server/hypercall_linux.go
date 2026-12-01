package server

import (
	"context"

	"chat-agent/internal/hypercall"
)

// GuestDiagnostics supplies only projected read operations. The launcher must
// provide the per-call policy and private audit sink before admitting a guest.
func (p Plugin) GuestDiagnostics(options hypercall.Options) hypercall.Options {
	options.Status = func(ctx context.Context, _ hypercall.Scope) (any, error) {
		report := hostStatus(ctx)
		delete(report, "disk")
		return report, nil
	}
	options.Logs = make(map[string]func(context.Context, int) (any, error), len(p.units))
	for _, unit := range p.units {
		options.Logs[unit] = func(ctx context.Context, lines int) (any, error) {
			return journalMetadata(ctx, lines, []string{unit})
		}
	}
	return options
}
