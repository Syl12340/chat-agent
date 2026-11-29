package workspace

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The model has to be able to find out what this machine can run before it writes
// shell commands. Without this it guesses program names and discovers the answer
// through failed calls, which costs steps and produces worse plans.
func TestEnvironmentDescribesTheRealMachine(t *testing.T) {
	plugin, _ := open(t)
	result, err := plugin.environment(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("workspace_env failed: %v", err)
	}
	var described environmentDescription
	if err := json.Unmarshal([]byte(result.Output), &described); err != nil {
		t.Fatalf("result is not the described shape: %v (%s)", err, result.Output)
	}
	if described.OS != runtime.GOOS || described.Arch != runtime.GOARCH {
		t.Fatalf("reported %s/%s, running on %s/%s", described.OS, described.Arch, runtime.GOOS, runtime.GOARCH)
	}
	// The working directory is a fact the model plans around, so it must be the real
	// one the plugin was given rather than a guess.
	if described.Workdir != "." {
		t.Fatalf("workdir = %q, want a workspace-relative handle", described.Workdir)
	}
	// A program list that claims nothing would be useless; one that claims everything
	// would be a guess. Both are wrong: it must reflect what LookPath actually found.
	if len(described.Programs) == 0 && len(described.Missing) == 0 {
		t.Fatal("the environment described neither present nor missing programs")
	}
	for name := range described.Programs {
		if !slices.Contains(probePrograms, name) {
			t.Fatalf("reported an unprobed program %q", name)
		}
	}
	// Network policy is stated as a fact because the sandbox enforces it; a model that
	// does not know the shell has no network will keep trying to use it.
	if described.Available && !strings.Contains(described.Network, "denied") {
		t.Fatalf("network policy was not stated: %q", described.Network)
	}
}

// The list has to be measured per call. A cached answer is exactly the kind of claim
// that goes stale after a deploy adds or removes a program.
func TestEnvironmentKeepsPresentAndMissingApart(t *testing.T) {
	plugin, _ := open(t)
	result, err := plugin.environment(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var described environmentDescription
	if err := json.Unmarshal([]byte(result.Output), &described); err != nil {
		t.Fatal(err)
	}
	for _, name := range described.Missing {
		if _, found := described.Programs[name]; found {
			t.Fatalf("%q is listed as both present and missing", name)
		}
	}
	if len(described.Missing) > 0 {
		var explained bool
		for _, note := range described.Notes {
			if strings.Contains(note, "missing_programs") {
				explained = true
			}
		}
		if !explained {
			t.Fatal("missing programs were not explained in notes")
		}
	}
}

// A tool that exists but is missing from the manifest is invisible to the model; one
// declared and not registered is a promise the plugin cannot keep. The two lists are
// written by hand in different methods, so this check is what keeps them together.
func TestManifestDeclaresEveryWorkspaceToolIncludingEnv(t *testing.T) {
	plugin, _ := open(t)
	declared := plugin.Manifest().Spec.Tools
	if !slices.Contains(declared, "workspace_env") {
		t.Fatalf("workspace_env is missing from the manifest, so the model never sees it: %v", declared)
	}
	// The tools that are always present must all be there.
	for _, required := range []string{"workspace_list", "workspace_read", "workspace_search", "workspace_write", "workspace_share"} {
		if !slices.Contains(declared, required) {
			t.Fatalf("%s is missing from the manifest: %v", required, declared)
		}
	}
}
