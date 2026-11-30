//go:build !windows && !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package storage

import (
	"errors"
	"os"
)

func claimGuard(path string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}

func ownerGone(int) bool { return false }
