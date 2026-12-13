package turns

// Only an explicitly marked, never-started channel queue can be dispatched
// across a restart. Paused, running and restored queues never qualify.
func (s *Store) WaitForCapacity(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	if st.Paused {
		return ErrConflict
	}
	queued := false
	for _, t := range st.Items {
		if t.Status == "running" || t.Status == "queued" && t.Origin.Kind != "channel" {
			return ErrConflict
		}
		queued = queued || t.Status == "queued"
	}
	if !queued {
		return ErrConflict
	}
	if st.WaitingCapacity {
		return nil
	}
	next := clone(st)
	next.WaitingCapacity = true
	next.Version = max(7, next.Version)
	return s.save(next)
}

func (s *Store) WaitingTurns(id string) ([]Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil || st.Paused || !st.WaitingCapacity {
		return nil, err
	}
	var result []Turn
	for _, t := range st.Items {
		if t.Status == "queued" {
			result = append(result, cloneTurn(t.Turn))
		}
	}
	return result, nil
}

// Reject a stale binding before its first model step without pausing unrelated
// messages in the same app conversation.
func (s *Store) RejectStaleBatch(id, batch string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil {
		return err
	}
	next := clone(st)
	changed := false
	for i := range next.Items {
		t := &next.Items[i]
		if t.Status == "running" && t.BatchID == batch && t.Origin.Kind == "channel" && t.Origin.ConversationKind == "private" {
			t.Status = "canceled"
			t.Content, t.Images = "", nil
			t.BatchID = ""
			t.EndIndex = t.StartIndex
			t.Error = "私聊绑定已变更，未执行这条消息。"
			changed = true
		}
	}
	if !changed {
		return ErrConflict
	}
	return s.save(next)
}
