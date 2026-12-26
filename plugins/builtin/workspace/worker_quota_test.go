package workspace

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerMemoryBudget(t *testing.T) {
	// The deployed independent worker: 640 MiB ceiling, 512 MiB task.
	if err := WorkerMemoryBudget(640<<20, 512<<20, 1); err != nil {
		t.Fatalf("640 MiB should fit one 512 MiB task plus the 128 MiB reserve: %v", err)
	}
	if err := WorkerMemoryBudget(640<<20, 512<<20, 2); err == nil {
		t.Fatal("two 512 MiB tasks were admitted under a 640 MiB ceiling")
	}
	// The unit file defaults: 1 GiB ceiling, 768 MiB task.
	if err := WorkerMemoryBudget(1<<30, 768<<20, 1); err != nil {
		t.Fatalf("1 GiB should fit one 768 MiB task: %v", err)
	}
	if err := WorkerMemoryBudget(1<<30, 768<<20, 2); err == nil {
		t.Fatal("two 768 MiB tasks were admitted under a 1 GiB ceiling")
	}
	// No discovered cgroup limit (developer machine, tests): skip the check.
	if err := WorkerMemoryBudget(0, 512<<20, 4); err != nil {
		t.Fatalf("missing ceiling should not fail: %v", err)
	}
	if err := WorkerMemoryBudget(1<<30, 512<<20, 0); err == nil {
		t.Fatal("zero concurrency accepted")
	}
	if err := WorkerMemoryBudget(1<<30, 512<<20, workerMaxConcurrency+1); err == nil {
		t.Fatal("absurd concurrency accepted")
	}
}

func TestWorkerConcurrencyDefaultsToOne(t *testing.T) {
	for _, value := range []string{"", "0", "-1", "abc", "99"} {
		t.Setenv("CHAT_SHELL_CONCURRENCY", value)
		if got := workerConcurrency(); got != 1 {
			t.Fatalf("CHAT_SHELL_CONCURRENCY=%q produced %d, want default 1", value, got)
		}
	}
	t.Setenv("CHAT_SHELL_CONCURRENCY", "3")
	if got := workerConcurrency(); got != 3 {
		t.Fatalf("CHAT_SHELL_CONCURRENCY=3 produced %d", got)
	}
}

func TestCheckTaskMemoryCeiling(t *testing.T) {
	dir := t.TempDir()
	write := func(name, value string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// 512 MiB holds the default 384 MiB task plus the 128 MiB reserve.
	if err := checkTaskMemoryCeiling(write("ok.max", "536870912\n"), "402653184"); err != nil {
		t.Fatalf("512 MiB should fit a 384 MiB task: %v", err)
	}
	// The old 128 MiB start.sh budget no longer fits the default task.
	if err := checkTaskMemoryCeiling(write("small.max", "134217728\n"), "402653184"); err == nil {
		t.Fatal("128 MiB ceiling accepted a 384 MiB task")
	}
	if err := checkTaskMemoryCeiling(write("unlimited.max", "max\n"), "402653184"); err != nil {
		t.Fatalf("max ceiling should skip the check: %v", err)
	}
	if err := checkTaskMemoryCeiling(filepath.Join(dir, "missing"), "402653184"); err != nil {
		t.Fatalf("missing ceiling file should skip the check: %v", err)
	}
}
