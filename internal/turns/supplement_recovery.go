package turns

import "chat-agent/internal/probe"

// Called once when opening a session, before a new worker is admitted.
// If the parent was interrupted, a journal entry proves the supplement
// was attached. Only unattached requests return to the paused queue.
func (s *Store) RecoverSupplements(id string, messages []probe.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(id)
	if err != nil || st.Version < 7 || !st.Paused {
		return err
	}
	interrupted := map[string]bool{}
	for _, t := range st.Items {
		if t.Status == "interrupted" {
			interrupted[t.ID] = true
		}
	}
	if len(interrupted) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, m := range messages {
		if m.Origin == "supplement" && m.Role == "user" {
			seen[m.ID] = true
		}
	}
	var next *state
	for i, t := range st.Items {
		if t.Status != "supplement" || t.SupplementID == "" || !interrupted[t.BatchID] || seen[t.SupplementID] || t.Content == "" {
			continue
		}
		if next == nil {
			next = clone(st)
		}
		item := &next.Items[i]
		item.Status, item.BatchID, item.SupplementID = "queued", "", ""
	}
	if next == nil {
		return nil
	}
	return s.save(next)
}
