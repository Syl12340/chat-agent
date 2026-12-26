//go:build linux

package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

type shellGroup struct {
	path string
}

func newShellGroup() (*shellGroup, error) { return newShellGroupFor(false) }
func newShellGroupFor(shared bool) (*shellGroup, error) {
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
	memory, tasks := "402653184", "96"
	if value := os.Getenv("CHAT_SHELL_TASK_MEMORY_BYTES"); value != "" {
		number, err := strconv.ParseUint(value, 10, 32)
		if err != nil || number < 64<<20 || number > 2<<30 {
			_ = os.Remove(path)
			return nil, errors.New("invalid task memory budget")
		}
		memory = value
	}
	if value := os.Getenv("CHAT_SHELL_TASKS_MAX"); value != "" {
		number, err := strconv.ParseUint(value, 10, 16)
		if err != nil || number < 16 || number > 256 {
			_ = os.Remove(path)
			return nil, errors.New("invalid task process budget")
		}
		tasks = value
	}
	cpu := "200000 100000"
	if shared {
		mem, _ := strconv.ParseUint(memory, 10, 64)
		pids, _ := strconv.ParseUint(tasks, 10, 64)
		memory = strconv.FormatUint(mem/2, 10)
		tasks = strconv.FormatUint(pids/2, 10)
		cpu = "100000 100000"
	}
	// The containing cgroup (CHAT_SHELL_CGROUP_ROOT itself) is the ceiling all
	// task groups share. A task that asks for more than the ceiling minus the
	// reserve would be OOM-killed by the parent instead of its own limit.
	if err := checkTaskMemoryCeiling(filepath.Join(base, "memory.max"), memory); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	for name, value := range map[string]string{
		"memory.max": memory, "memory.swap.max": "0", "memory.oom.group": "1",
		"pids.max": tasks, "cpu.max": cpu,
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
