//go:build linux || darwin || freebsd || openbsd || netbsd || dragonfly

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func claimGuard(path string) (*os.File, error) {
	file, err := os.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

func ownerGone(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }
