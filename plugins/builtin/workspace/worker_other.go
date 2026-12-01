//go:build !linux

package workspace

import (
	"context"
	"errors"
)

func RunShellWorker() error { return errors.New("the shell worker requires Linux") }

func RunNamespaceEntry([]string) int { return 70 }

func (*isolatedShell) run(context.Context, string, string, string, string, bool, string, *liveShellJob) (shellResult, error) {
	return unavailableShell(), errors.New("namespace isolation requires Linux")
}
