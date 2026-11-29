//go:build linux

package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type shellGroup struct {
	path string
}

func newShellGroup() (*shellGroup, error) {
	base := os.Getenv("CHAT_SHELL_CGROUP_ROOT")
	if base == "" {
		return nil, nil
	}
	var fs syscall.Statfs_t
	if !filepath.IsAbs(base) || syscall.Statfs(base, &fs) != nil || fs.Type != 0x63677270 {
		return nil, errors.New("shell cgroup root is not a cgroup v2 directory")
	}
	path, err := os.MkdirTemp(base, "ca-shell-")
	if err != nil {
		return nil, fmt.Errorf("allocate task cgroup: %w", err)
	}
	group := &shellGroup{path: path}
	for name, value := range map[string]string{
		"memory.max": "134217728", "memory.swap.max": "0", "memory.oom.group": "1",
		"pids.max": "32", "cpu.max": "100000 100000",
	} {
		f, err := os.OpenFile(filepath.Join(path, name), os.O_WRONLY, 0)
		if err == nil {
			_, writeErr := f.WriteString(value)
			err = errors.Join(writeErr, f.Close())
		}
		if err != nil {
			_ = os.Remove(path)
			return nil, fmt.Errorf("apply task limit %s: %w", name, err)
		}
	}
	if err := group.kill(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("verify task cancellation: %w", err)
	}
	return group, nil
}

func (g *shellGroup) kill() error {
	f, err := os.OpenFile(filepath.Join(g.path, "cgroup.kill"), os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, writeErr := f.WriteString("1")
	return errors.Join(writeErr, f.Close())
}

func (g *shellGroup) close() {
	_ = g.kill()
	for range 20 {
		if os.Remove(g.path) == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
