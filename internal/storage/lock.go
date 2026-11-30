package storage

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ClaimLock keeps the existing on-disk lock marker used by older binaries and
// offline maintenance. A separate, short-lived OS lock serializes stale-marker
// recovery across processes. Never reclaim a live or unreadable owner.
func ClaimLock(path string) error {
	guard, err := claimGuard(path)
	if errors.Is(err, errors.ErrUnsupported) {
		return claimLegacyLock(path)
	}
	if err != nil {
		return err
	}
	defer guard.Close()

	current, err := os.Open(path)
	if err == nil {
		raw, readErr := io.ReadAll(io.LimitReader(current, 256))
		if err := errors.Join(readErr, current.Close()); err != nil {
			return err
		}
		owner, _, _ := strings.Cut(strings.TrimSpace(string(raw)), " ")
		pid, parseErr := strconv.ParseInt(strings.TrimPrefix(owner, "pid="), 10, 32)
		if !strings.HasPrefix(owner, "pid=") || parseErr != nil || pid < 1 || !ownerGone(int(pid)) {
			return fmt.Errorf("writer already holds %s: %w", filepath.Base(path), os.ErrExist)
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	stage := path + ".creating"
	if err := os.Remove(stage); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	marker, err := os.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(marker.Name())
	_, writeErr := fmt.Fprintf(marker, "pid=%d\n", os.Getpid())
	if err := errors.Join(writeErr, marker.Close()); err != nil {
		return err
	}
	// Link publishes the complete marker with no replacement. Legacy writers
	// using O_EXCL still cannot race us and acquire the same lock.
	return os.Link(marker.Name(), path)
}

func claimLegacyLock(path string) error {
	marker, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := fmt.Fprintf(marker, "pid=%d\n", os.Getpid())
	if err := errors.Join(writeErr, marker.Close()); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
