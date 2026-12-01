package hypercall

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"chat-agent/internal/storage"
)

// CreateAudit allocates a new, private ledger for one instance. A launcher
// cannot reuse an instance ID after a restart. The old file remains available
// for reconciliation of actions whose last record was "executing".
func CreateAudit(dir string, scope Scope) (func(AuditRecord) error, func() error, error) {
	info, err := os.Lstat(dir)
	if err != nil || !filepath.IsAbs(dir) || !info.IsDir() || info.Mode().Perm()&0077 != 0 ||
		!storage.ValidID(scope.InstanceID) {
		return nil, nil, errors.New("hypercall audit needs an absolute private ledger directory and instance ID")
	}
	f, err := os.OpenFile(filepath.Join(dir, scope.InstanceID+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, nil, err
	}
	parent, err := os.Open(dir)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	err = parent.Sync()
	_ = parent.Close()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	var mu sync.Mutex
	appendRecord := func(record AuditRecord) error {
		if record.Scope != scope {
			return errors.New("hypercall audit scope mismatch")
		}
		mu.Lock()
		defer mu.Unlock()
		if err := json.NewEncoder(f).Encode(record); err != nil {
			return err
		}
		return f.Sync()
	}
	closeLedger := func() error {
		mu.Lock()
		defer mu.Unlock()
		return f.Close()
	}
	return appendRecord, closeLedger, nil
}
