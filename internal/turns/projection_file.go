package turns

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"chat-agent/internal/storage"
)

const ledgerLimit = 12 << 20

func readLedger(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("turn projection must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, ledgerLimit+1))
	return raw, errors.Join(readErr, f.Close())
}

func snapshotProjection(id, path string) error {
	raw, err := ReadProjection(id, path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	// Keep an independent inode even if the next replacement fails and
	// an external writer subsequently truncates the primary in place.
	return storage.ReplaceDurable(path+".bak", raw)
}

// ReadProjection reads the selected generation. If its primary is corrupt,
// preserve it before restoring the last readable copy from that same generation.
// Callers serialize this with writes to the projection.
func ReadProjection(id, path string) ([]byte, error) {
	raw, readErr := readLedger(path)
	missing := errors.Is(readErr, os.ErrNotExist)
	if readErr != nil && !missing {
		return nil, readErr
	}
	var corrupt error
	if !missing {
		// A newer writer's file is not corruption. Never silently overwrite
		// it with an older backup that predates the last admitted work.
		var header struct {
			Version int `json:"version"`
		}
		if json.Unmarshal(raw, &header) == nil && header.Version > 7 {
			return nil, errors.New("newer turn ledger format; use a compatible server")
		}
		if _, _, corrupt = decodeState(id, raw); corrupt == nil {
			return raw, nil
		}
	}
	backup, err := readLedger(path + ".bak")
	if errors.Is(err, os.ErrNotExist) {
		if missing {
			return nil, readErr
		}
		return nil, fmt.Errorf("invalid turn projection without backup: %w", corrupt)
	}
	if err != nil {
		return nil, fmt.Errorf("read turn projection backup: %v", err)
	}
	recovered, _, err := decodeState(id, backup)
	if err != nil {
		return nil, fmt.Errorf("invalid turn projection backup: %w", err)
	}
	// The lost primary may have dispatched a request still shown as queued
	// in the backup. Restoring such requests must never make them runnable.
	recovered.Paused = true
	recovered.WaitingCapacity = false
	for i := range recovered.Items {
		item := &recovered.Items[i]
		if item.Status == "queued" {
			item.Status = "interrupted"
			item.Error = "记录已从备份恢复；无法确认此前是否已执行。"
		}
	}
	restored, err := json.Marshal(recovered)
	if err != nil {
		return nil, err
	}
	if len(restored) > ledgerLimit {
		return nil, ErrLimit
	}
	if !missing {
		quarantine := fmt.Sprintf("%s.corrupt.%d", path, time.Now().UnixNano())
		if err := os.Link(path, quarantine); err != nil {
			return nil, fmt.Errorf("quarantine turn projection: %w", err)
		}
		if err := storage.SyncDir(filepath.Dir(path)); err != nil {
			return nil, err
		}
	}
	if err := storage.ReplaceDurable(path, restored); err != nil {
		return nil, fmt.Errorf("restore turn projection: %w", err)
	}
	return restored, nil
}

func purgeProjectionBackups(path string) error {
	dir, name := filepath.Dir(path), filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == name+".bak" || strings.HasPrefix(entry.Name(), name+".corrupt.") {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return storage.SyncDir(dir)
}
