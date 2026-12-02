package webscript

import (
	"context"
	"sync"
	"time"
)

// Long plans have to be observable and cancellable through the same operation
// identity the rest of the harness uses, and a caller that lost its connection must
// be able to ask "what happened" instead of running the plan again. That is what
// this registry is: a bounded, process-lifetime table of runs by operation id.
//
// It deliberately is not a durable job queue. The host already owns durable
// operation records (probe.RunRecorder) and this registry keys on the operation id
// the host supplies, so a restart loses only the in-memory view, not the identity:
// the caller is told OUTCOME_UNKNOWN and can check the host's record instead of
// replaying side effects.
const (
	maxOperations           = 64
	maxOperationsPerSession = 16
	operationTTL            = 20 * time.Minute
)

type operation struct {
	id      string
	session string
	digest  string
	status  string
	started time.Time
	ended   time.Time
	// envelope is the terminal reply, or the last known view while running.
	envelope *Envelope
	// stepsDone and stepCount let a status query report progress without holding
	// the run's own state.
	stepsDone int
	stepCount int
	artifacts []Artifact
	restored  bool
	// cancelRequested distinguishes "the caller cancelled it" from "the caller's
	// connection went away", which are different outcomes for the model.
	cancelRequested bool
	cancel          context.CancelFunc
	done            chan struct{}
}

type operationStore struct {
	mu       sync.Mutex
	ops      map[string]*operation
	order    []string
	now      func() time.Time
	closed   bool
	wg       sync.WaitGroup
	receipts string
}

func newOperationStore(now func() time.Time) *operationStore {
	return &operationStore{ops: map[string]*operation{}, now: now}
}

// create registers a run. A duplicate id inside the same conversation is refused
// because silently replacing it would destroy the reply the caller is polling for.
func (s *operationStore) create(id, session, digest string, stepCount int, lookupOnly bool) (*operation, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	if existing := s.ops[id]; existing != nil {
		snapshot := *existing
		return &snapshot, false, nil
	}
	if existing, err := s.readReceipt(session, id); err != nil || existing != nil {
		return existing, false, err
	}
	if s.closed || lookupOnly {
		return nil, false, nil
	}
	count := 0
	for _, entry := range s.ops {
		if entry.session == session {
			count++
		}
	}
	if len(s.ops) >= maxOperations || count >= maxOperationsPerSession {
		// Keep live work addressable. Only a terminal result can leave the cache.
		for i, key := range s.order {
			entry := s.ops[key]
			if entry.status == StatusRunning || (count >= maxOperationsPerSession && entry.session != session) {
				continue
			}
			delete(s.ops, key)
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
		if len(s.ops) >= maxOperations {
			return nil, false, nil
		}
		count = 0
		for _, entry := range s.ops {
			if entry.session == session {
				count++
			}
		}
		if count >= maxOperationsPerSession {
			return nil, false, nil
		}
	}
	entry := &operation{id: id, session: session, digest: digest, status: StatusRunning, started: s.now(), stepCount: stepCount, done: make(chan struct{})}
	if err := s.prepareReceipt(entry); err != nil {
		return nil, false, err
	}
	s.ops[id] = entry
	s.order = append(s.order, id)
	s.wg.Add(1)
	return nil, true, nil
}

func (s *operationStore) close() {
	s.mu.Lock()
	s.closed = true
	for _, entry := range s.ops {
		if entry.status == StatusRunning {
			entry.cancelRequested = true
			if entry.cancel != nil {
				entry.cancel()
			}
		}
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *operationStore) get(id, session string) (*operation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	entry, ok := s.ops[id]
	if !ok {
		entry, err := s.readReceipt(session, id)
		return entry, err == nil && entry != nil
	}
	snapshot := *entry
	return &snapshot, true
}

// setCancel stores the cancel function so a second call can stop this run. The
// operation is already visible; a caller that cancels before the run stored it is
// handled by the status check in cancel().
func (s *operationStore) setCancel(id string, cancel context.CancelFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.ops[id]; entry != nil {
		entry.cancel = cancel
		if entry.cancelRequested {
			cancel()
		}
	}
}

func (s *operationStore) progress(id string, stepsDone int, artifacts []Artifact) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry := s.ops[id]; entry != nil {
		entry.stepsDone = stepsDone
		entry.artifacts = append(entry.artifacts[:0], artifacts...)
		return s.writeReceipt(entry)
	}
	return nil
}

// finish records the terminal reply once. A cancelled run may finish after the
// cancel was requested, and the reply it produces is the one that says what was
// completed, so it still replaces the running state.
func (s *operationStore) finish(id string, envelope *Envelope) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.ops[id]
	if entry == nil || entry.status != StatusRunning {
		return
	}
	defer s.wg.Done()
	defer close(entry.done)
	entry.envelope = envelope
	entry.status = envelope.Status
	entry.ended = s.now()
	entry.cancel = nil
	if err := s.writeReceipt(entry); err != nil {
		out := unknownReceipt(entry, "the plan ran but its terminal receipt could not be saved; verify its files before retrying")
		*envelope = out
		entry.status = out.Status
	}
}

type OperationSummary struct {
	ID      string
	Status  string
	Updated time.Time
}

func (r *Runtime) SessionOperations(session string) []OperationSummary {
	if r == nil {
		return nil
	}
	s := r.ops
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []OperationSummary
	for i := len(s.order) - 1; i >= 0; i-- {
		entry := s.ops[s.order[i]]
		if entry == nil || entry.session != session {
			continue
		}
		status, updated := entry.status, entry.ended
		if status == StatusRunning && entry.cancelRequested {
			status = "cancel_requested"
		}
		if updated.IsZero() {
			updated = entry.started
		}
		out = append(out, OperationSummary{entry.id, status, updated})
	}
	return out
}

func (r *Runtime) StopSession(ctx context.Context, session string) error {
	if r == nil {
		return nil
	}
	s := r.ops
	s.mu.Lock()
	var pending []<-chan struct{}
	for _, entry := range s.ops {
		if entry.session == session && entry.status == StatusRunning {
			entry.cancelRequested = true
			if entry.cancel != nil {
				entry.cancel()
			}
			pending = append(pending, entry.done)
		}
	}
	s.mu.Unlock()
	for _, done := range pending {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
	return nil
}

// requestCancel marks the run and returns whether it was still running. The caller
// reads the confirmation from the returned state: cancel is a request, and the
// terminal reply reports what had already happened.
func (s *operationStore) requestCancel(id string) (running bool, found bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.ops[id]
	if entry == nil {
		return false, false
	}
	if entry.status != StatusRunning {
		return false, true
	}
	entry.cancelRequested = true
	if entry.cancel != nil {
		entry.cancel()
	}
	return true, true
}

func (s *operationStore) isCancelRequested(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.ops[id]
	return entry != nil && entry.cancelRequested
}

// pruneLocked drops runs older than the TTL, so a long-lived server does not keep
// every envelope it ever produced.
func (s *operationStore) pruneLocked() {
	if len(s.order) == 0 {
		return
	}
	cutoff := s.now().Add(-operationTTL)
	kept := s.order[:0]
	for _, id := range s.order {
		entry := s.ops[id]
		if entry == nil {
			continue
		}
		stamp := entry.started
		if !entry.ended.IsZero() {
			stamp = entry.ended
		}
		if entry.status != StatusRunning && stamp.Before(cutoff) {
			delete(s.ops, id)
			continue
		}
		kept = append(kept, id)
	}
	s.order = kept
}

// view is the status reply for one operation, so a caller polling a running plan
// sees progress rather than a bare "running".
func (o *operation) view(replayed bool) Envelope {
	if o.envelope != nil {
		out := *o.envelope
		out.Replayed = replayed
		return out
	}
	out := newEnvelope(ActionRun, TargetStatic)
	out.OK = true
	out.Status = o.status
	out.OperationID = o.id
	out.Budget = &Budget{StepsUsed: o.stepsDone, StepsLimit: o.stepCount}
	out.Next = "this run is still working; call web_script with action=status and the same operation_id. Do not start the same plan again while it is running."
	return out
}
