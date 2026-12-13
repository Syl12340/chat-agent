package api

import (
	"context"

	"chat-agent/internal/probe"
)

// RunCoordinator governs the existing per-session runs under Server.mu.
// A parked run still owns its session and journal, but lends its model slot.
// Ready continuations take precedence over new work, in wake-up order.
type RunCoordinator struct{ ready []*runState }

const maxActiveRuns = 4
const maxResidentRuns = 12

func (s *Server) activeRunsLocked() int {
	used := 0
	for _, state := range s.runs {
		if state == nil || state.waiting == nil {
			used++
		}
	}
	return used
}

func (s *Server) canStartLocked() bool {
	return len(s.runs) < maxResidentRuns && s.activeRunsLocked() < maxActiveRuns
}

func (s *Server) wakeReadyLocked() {
	for !s.closing && len(s.coordinator.ready) > 0 && s.activeRunsLocked() < maxActiveRuns {
		state := s.coordinator.ready[0]
		s.coordinator.ready = s.coordinator.ready[1:]
		if state.resume == nil {
			continue
		}
		state.waiting = nil
		close(state.resume)
		state.resume = nil
	}
}

func (s *Server) parkReceipt(id string, state *runState) func(context.Context, probe.Checkpoint, func(context.Context) error) error {
	return func(ctx context.Context, point probe.Checkpoint, watch func(context.Context) error) (err error) {
		s.mu.Lock()
		if s.runs[id] != state || s.closing || ctx.Err() != nil {
			s.mu.Unlock()
			return context.Canceled
		}
		state.waiting = &point
		s.drainCapacityLocked()
		s.mu.Unlock()
		// Rejoin even on a read error or plugin panic. A canceled worker leaves
		// via releaseRun without starting another model request.
		defer func() {
			s.mu.Lock()
			if s.runs[id] != state || s.closing || ctx.Err() != nil {
				s.mu.Unlock()
				err = context.Canceled
				return
			}
			ready := make(chan struct{})
			state.resume = ready
			s.coordinator.ready = append(s.coordinator.ready, state)
			s.wakeReadyLocked()
			s.mu.Unlock()
			select {
			case <-ready:
			case <-ctx.Done():
				s.mu.Lock()
				state.resume = nil
				for i, queued := range s.coordinator.ready {
					if queued == state {
						s.coordinator.ready = append(s.coordinator.ready[:i], s.coordinator.ready[i+1:]...)
						break
					}
				}
				s.mu.Unlock()
				err = ctx.Err()
			}
		}()
		return watch(ctx)
	}
}
