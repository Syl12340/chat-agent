package vmruntime

import (
	"slices"
	"strings"
	"testing"
)

func TestOCILimitsFailClosed(t *testing.T) {
	config := OCIConfig{
		ImageID: "sha256:" + strings.Repeat("a", 64), SocketRoot: "/run/guest",
		GraphRoot: "/srv/guest", MemoryMiB: 384, PIDs: 96, DiskMiB: 4096, CPUMilli: 750,
	}
	driver, err := NewRootlessOCI(config)
	if err != nil {
		t.Fatal(err)
	}
	args := driver.launchArgs("fixture", "/run/guest/one")
	for _, want := range []string{
		"--label=ca.managed=true", "--pull=never", "--network=none", "--memory=384m", "--memory-swap=384m",
		"--pids-limit=96", "--cpus=0.75", "--volume=/run/guest/one:/run/ca:ro,nosuid,nodev,noexec", config.ImageID,
	} {
		if !slices.Contains(args, want) {
			t.Fatalf("missing OCI isolation flag %s", want)
		}
	}
	if !limitsApplied([]byte("402653184\n0\n96\n75000 100000\n"), config) {
		t.Fatal("matching effective limits were rejected")
	}
	for _, missing := range []string{
		"max\n0\n96\n200000 100000\n",
		"402653184\nmax\n96\n200000 100000\n",
		"402653184\n0\nmax\n200000 100000\n",
		"402653184\n0\n96\nmax 100000\n",
	} {
		if limitsApplied([]byte(missing), config) {
			t.Fatalf("started a guest with unlimited cgroup resource: %q", missing)
		}
	}
}

func TestOCIConfigRequiresExplicitCPUQuota(t *testing.T) {
	base := OCIConfig{
		ImageID: "sha256:" + strings.Repeat("a", 64), SocketRoot: "/run/guest",
		GraphRoot: "/srv/guest", MemoryMiB: 384, PIDs: 96, DiskMiB: 4096,
	}
	if _, err := NewRootlessOCI(base); err == nil {
		t.Fatal("missing CPU quota was silently defaulted instead of failing closed")
	}
	base.CPUMilli = 100
	if _, err := NewRootlessOCI(base); err != nil {
		t.Fatalf("explicit CPU quota rejected: %v", err)
	}
}
