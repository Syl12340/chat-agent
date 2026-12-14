package probe

import (
	"context"
	"encoding/json"
	"time"
)

type monitorKey struct{}
type receiptMonitor struct {
	parent     context.Context
	point      Checkpoint
	limit      time.Duration
	park       func(context.Context, Checkpoint, func(context.Context) error) error
	mark       func(Checkpoint)
	check      func() error
	authorized func(context.Context) error
	capture    func(receiptMonitor, string, func(context.Context) (string, error))
}

// observe never calls a generic dispatcher. The registered tool supplies its
// own read-only closure. Each read keeps a deadline, the wait has no wall timer.
func (m receiptMonitor) observe(value string, wake func() bool, read func(context.Context) (string, error)) (string, error) {
	var rec struct {
		ID          string `json:"operation_id"`
		Status      string `json:"status"`
		Interactive bool   `json:"interactive"`
	}
	if json.Unmarshal([]byte(value), &rec) != nil || rec.ID == "" || rec.ID != m.point.PendingOperationID || rec.Interactive || wake() {
		return value, nil
	}
	switch rec.Status {
	case "running", "queued", "pending", "cancel_requested":
	default:
		return value, nil
	}
	m.point.ReceiptStatus = rec.Status
	m.mark(m.point)
	err := m.park(m.parent, m.point, func(ctx context.Context) error {
		ticker := time.NewTicker(650 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
			if wake() {
				return nil
			}
			if m.check != nil {
				if err := m.check(); err != nil {
					return err
				}
			}
			if m.authorized != nil {
				if err := m.authorized(ctx); err != nil {
					return err
				}
			}
			d := m.limit
			if d <= 0 || d > 12*time.Second {
				d = 12 * time.Second
			}
			child, cancel := context.WithTimeout(ctx, d)
			current, err := read(child)
			cancel()
			if err != nil {
				return err
			}
			if current != value {
				value = current
				return nil
			}
		}
	})
	if err != nil {
		return "", err
	}
	return value, nil
}
