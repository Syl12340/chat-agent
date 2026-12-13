package vmruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"

	"chat-agent/internal/hypercall"
	"chat-agent/internal/storage"
)

var (
	ErrBusy         = errors.New("INSTANCE_BUSY")
	ErrDisconnected = errors.New("INSTANCE_DISCONNECTED")
	ErrQuota        = errors.New("QUOTA_EXCEEDED")
)

type Capabilities struct {
	WritableRootFS bool `json:"writable_rootfs"`
	Snapshot       bool `json:"snapshot"`
	Hypercall      bool `json:"hypercall"`
	PackageProxy   bool `json:"package_proxy"`
}

// RuntimeStatus describes launcher state, not a promise that an idle guest is
// healthy. A successful command is the last observed contact with the guest.
type RuntimeStatus struct {
	ActiveBackend    string       `json:"active_backend"`
	InstanceID       string       `json:"instance_id,omitempty"`
	InstanceState    string       `json:"instance_state"`
	Capabilities     Capabilities `json:"capabilities"`
	MemoryQuotaBytes int64        `json:"memory_quota_bytes"`
	ActiveTasks      int          `json:"active_tasks"`
}

// Factory is trusted host wiring. It must bind policy/audit to the supplied
// scope; neither the guest nor shell arguments may choose broker permissions.
type Factory func(hypercall.Scope) (Driver, *hypercall.Broker, error)

type ManagerConfig struct {
	Backend          string
	MaxInstances     int
	MemoryQuotaBytes int64
	Capabilities     Capabilities
	Factory          Factory
}

type scopeKey struct{ session, role string }
type managedInstance struct {
	scope         hypercall.Scope
	instance      Instance
	broker        *hypercall.Broker
	state         string
	cancel        context.CancelFunc
	done          chan struct{}
	stopRequested bool
}

// Manager owns process-local instance handles. It never silently restarts a
// degraded instance or retries a command whose external effects are unknown.
type Manager struct {
	mu      sync.Mutex
	config  ManagerConfig
	entries map[scopeKey]*managedInstance
	closing bool
}

func NewManager(config ManagerConfig) (*Manager, error) {
	if config.Factory == nil || config.MaxInstances < 1 || config.MemoryQuotaBytes <= 0 || config.Backend != "rootless_oci" {
		return nil, ErrUnavailable
	}
	// RootlessOCI currently owns a single dedicated GraphRoot lock and active slot.
	if config.MaxInstances > 1 {
		config.MaxInstances = 1
	}
	return &Manager{config: config, entries: make(map[scopeKey]*managedInstance)}, nil
}

type Lease struct {
	Instance Instance
	Context  context.Context
	manager  *Manager
	entry    *managedInstance
	once     sync.Once
}

// Acquire serializes commands within a session and role, but does not hold a
// global lock during driver startup or execution.
func (m *Manager) Acquire(ctx context.Context, session, role string) (*Lease, error) {
	if !storage.ValidID(session) || !storage.ValidID(role) {
		return nil, ErrUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := scopeKey{session, role}
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, ErrUnavailable
	}
	e := m.entries[key]
	if e != nil && e.state != "ready" {
		state := e.state
		m.mu.Unlock()
		if state == "degraded" {
			return nil, ErrDisconnected
		}
		return nil, ErrBusy
	}
	start := e == nil
	if start {
		if len(m.entries) >= m.config.MaxInstances {
			m.mu.Unlock()
			return nil, ErrQuota
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		e = &managedInstance{scope: hypercall.Scope{InstanceID: hex.EncodeToString(id[:]), SessionID: session, RoleID: role}, state: "starting"}
		m.entries[key] = e
	}
	runCtx, cancel := context.WithCancel(ctx)
	e.cancel, e.done = cancel, make(chan struct{})
	if !start {
		e.state = "busy"
	}
	m.mu.Unlock()
	lease := &Lease{Instance: e.instance, Context: runCtx, manager: m, entry: e}
	if start {
		driver, broker, err := m.config.Factory(e.scope)
		if err == nil && (driver == nil || broker == nil || broker.Scope() != e.scope) {
			err = ErrUnavailable
		}
		var instance Instance
		if err == nil {
			instance, err = driver.Start(runCtx, broker)
		}
		if err == nil && (instance == nil || instance.Scope() != e.scope) {
			err = ErrUnavailable
		}
		m.mu.Lock()
		e.instance, e.broker = instance, broker
		lease.Instance = instance
		if err == nil {
			err = runCtx.Err()
		}
		if err == nil && !e.stopRequested {
			e.state = "busy"
		}
		if instance == nil {
			// Detach before closing done, so a concurrent acquire can never
			// borrow this entry after cancellation.
			delete(m.entries, key)
		}
		m.mu.Unlock()
		if err != nil {
			if broker != nil {
				broker.Revoke()
			}
			lease.Release(errors.Join(ErrDisconnected, err))
			return nil, err
		}
	}
	if !start {
		if inspector, ok := lease.Instance.(Inspector); ok {
			if err := inspector.Inspect(runCtx); err != nil {
				lease.Release(err)
				if (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && !errors.Is(err, ErrDisconnected) {
					return nil, err
				}
				return nil, errors.Join(ErrDisconnected, err)
			}
		}
	}
	return lease, nil
}

// Release must be called even on command failure. A nonzero shell exit code or
// a clean single-command timeout (where the guest stays alive) leaves the
// instance ready; transport/guest disconnection marks it degraded.
func (l *Lease) Release(err error) {
	l.once.Do(func() {
		m, e := l.manager, l.entry
		m.mu.Lock()
		defer m.mu.Unlock()
		if e.state != "stopping" {
			e.state = "ready"
			cleanTimeout := err != nil &&
				(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)) &&
				!errors.Is(err, ErrDisconnected)
			if (err != nil && !cleanTimeout) || (err == nil && l.Context.Err() != nil) || e.stopRequested {
				e.state = "degraded"
			}
		}
		e.cancel()
		e.cancel = nil
		close(e.done)
	})
}

func (m *Manager) Status(session, role string) RuntimeStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := RuntimeStatus{ActiveBackend: m.config.Backend, InstanceState: "stopped", MemoryQuotaBytes: m.config.MemoryQuotaBytes}
	if e := m.entries[scopeKey{session, role}]; e != nil {
		s.InstanceID, s.InstanceState = e.scope.InstanceID, e.state
		if e.cancel != nil {
			s.ActiveTasks = 1
		}
		if e.state == "ready" || e.state == "busy" {
			s.Capabilities = m.config.Capabilities
		}
	}
	return s
}

// Destroy cancels and joins in-flight work before cleanup. Cleanup failure keeps
// the handle and capacity reserved so a later call can retry cleanup safely.
func (m *Manager) Destroy(ctx context.Context, session, role string) error {
	return m.destroy(ctx, session, role, false)
}

// DestroyIdle is the user-facing reset path. Check ownership under the
// acquisition mutex so a concurrent lease is never canceled by a reset.
func (m *Manager) DestroyIdle(ctx context.Context, session, role string) error {
	return m.destroy(ctx, session, role, true)
}

func (m *Manager) destroy(ctx context.Context, session, role string, idleOnly bool) error {
	key := scopeKey{session, role}
	m.mu.Lock()
	e := m.entries[key]
	if e == nil {
		m.mu.Unlock()
		return nil
	}
	if e.state == "stopping" || (idleOnly && (e.state == "starting" || e.state == "busy")) {
		m.mu.Unlock()
		return ErrBusy
	}
	e.state = "stopping"
	e.stopRequested = true
	done := e.done
	if e.cancel != nil {
		e.cancel()
	}
	m.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		m.mu.Lock()
		e.state = "degraded"
		m.mu.Unlock()
		return ctx.Err()
	}
	if e.broker != nil {
		e.broker.Revoke()
	}
	var err error
	if e.instance != nil {
		err = e.instance.Close(ctx)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.state = "degraded"
		return err
	}
	if m.entries[key] == e {
		delete(m.entries, key)
	}
	return nil
}

// DestroySession also works after the session deletion has been registered and
// the role can no longer be read through the session API.
func (m *Manager) DestroySession(ctx context.Context, session string) error {
	m.mu.Lock()
	var roles []string
	for key := range m.entries {
		if key.session == session {
			roles = append(roles, key.role)
		}
	}
	m.mu.Unlock()
	var failures []error
	for _, role := range roles {
		failures = append(failures, m.Destroy(ctx, session, role))
	}
	return errors.Join(failures...)
}

// Close stops admission before joining and cleaning up all known guests. Failed
// cleanup handles remain available for a subsequent Close or Destroy attempt.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closing = true
	keys := make([]scopeKey, 0, len(m.entries))
	for key := range m.entries {
		keys = append(keys, key)
	}
	for _, e := range m.entries {
		e.stopRequested = true
		if e.cancel != nil {
			e.cancel()
		}
	}
	m.mu.Unlock()
	var failures []error
	for _, key := range keys {
		if err := m.Destroy(ctx, key.session, key.role); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
