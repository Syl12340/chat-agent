package api

// releaseRun wakes durable work after every kind of foreground operation.
func (s *Server) releaseRun(id string, state *runState) {
	s.mu.Lock()
	if s.runs[id] == state {
		delete(s.runs, id)
		close(state.done)
		if !s.closing && s.turns != nil {
			s.drainCapacityLocked()
			pending, paused, err := s.turns.HasQueued(id)
			if sess := s.sessions[id]; err == nil && pending && !paused && sess != nil {
				if s.canStartLocked() {
					s.startTurnWorkerLocked(id, sess)
				} else {
					s.waitForSlotLocked(id)
				}
			}
		}
	}
	s.mu.Unlock()
	s.retryRemoteRecoveries()
}
