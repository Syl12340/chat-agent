package workspace

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// workerMemoryReserveBytes leaves room for the worker process itself and its
// bookkeeping outside the per-task cgroups.
const workerMemoryReserveBytes = 128 << 20

// workerMaxConcurrency caps CHAT_SHELL_CONCURRENCY so a typo cannot turn the
// worker into an unbounded fork bomb.
const workerMaxConcurrency = 16

// WorkerMemoryBudget verifies that the worker's cgroup memory ceiling can hold
// `concurrency` tasks at `taskMemory` each plus the worker's own reserve. A
// zero ceiling means no cgroup limit was found (developer machine, tests) and
// the check is skipped.
func WorkerMemoryBudget(ceiling, taskMemory uint64, concurrency int) error {
	if concurrency < 1 {
		return errors.New("shell worker concurrency must be at least 1")
	}
	if concurrency > workerMaxConcurrency {
		return fmt.Errorf("shell worker concurrency %d exceeds %d", concurrency, workerMaxConcurrency)
	}
	if taskMemory == 0 || ceiling == 0 {
		return nil
	}
	need := taskMemory*uint64(concurrency) + workerMemoryReserveBytes
	if need > ceiling {
		return fmt.Errorf("worker memory %d MiB < %d task(s) x %d MiB + %d MiB reserve; raise MemoryMax or lower CHAT_SHELL_CONCURRENCY",
			ceiling>>20, concurrency, taskMemory>>20, workerMemoryReserveBytes>>20)
	}
	return nil
}

// workerConcurrency is how many shell calls the independent worker runs at
// once. It defaults to 1: the deployed 640 MiB worker only fits one 512 MiB
// task plus its reserve, and over-subscribing would let the kernel OOM-kill a
// sibling task instead of the one that went over.
func workerConcurrency() int {
	value := strings.TrimSpace(os.Getenv("CHAT_SHELL_CONCURRENCY"))
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 || number > workerMaxConcurrency {
		return 1
	}
	return number
}

// checkTaskMemoryCeiling verifies the cgroup that contains the per-task groups
// has room for one admitted task plus the worker reserve. The in-process shell
// is the local-development fallback: it is budgeted for one task at a time.
// An unreadable file or `max` means the host set no ceiling; nothing to check.
func checkTaskMemoryCeiling(path, taskMemory string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	ceiling, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return nil // "max": no ceiling configured
	}
	task, err := strconv.ParseUint(taskMemory, 10, 64)
	if err != nil || task == 0 {
		return nil
	}
	if need := task + workerMemoryReserveBytes; need > ceiling {
		return fmt.Errorf("shell cgroup memory ceiling %d MiB < task %d MiB + %d MiB reserve; raise the shell cgroup budget or lower CHAT_SHELL_TASK_MEMORY_BYTES",
			ceiling>>20, task>>20, workerMemoryReserveBytes>>20)
	}
	return nil
}
