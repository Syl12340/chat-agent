package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"chat-agent/internal/localagent"
)

// Review 0.7.113 P1-2: after one artifact upload failed (503) and the file was
// moved, every reconnect died in the replay upload, so the old job stayed
// running and the next queued job never got a turn. The command has finished:
// record its receipt, let the endpoint take new work, and retry only the file.
func TestLocalArtifactFailureDoesNotBlockDevice(t *testing.T) {
	const device, token = "device-fixture", "fixture-token"
	q := newLocalQueue()
	s := &Server{config: Config{LocalAgent: LocalAgentConfig{Devices: map[string]string{device: token}}}, localQueue: q}
	var uploads atomic.Int32
	var acceptUploads atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/artifacts/") {
			uploads.Add(1)
			if !acceptUploads.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.localAgentStream(w, r)
	}))
	defer ts.Close()

	root := t.TempDir()
	guard, err := localagent.OpenGuard(root)
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	file := filepath.Join(root, "handout.txt")
	if err := os.WriteFile(file, []byte("lesson"), 0600); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(t.TempDir(), "receipts.json")
	task := func(id, kind string) localagent.Task {
		return localagent.Task{Protocol: localagent.Protocol, SessionID: "sess", RoleID: "companion", OperationID: id, Kind: kind}
	}
	old := task("op_old", "share")
	old.Artifacts = []string{"handout.txt"}
	mustEnqueue(t, q, old, device, time.Minute)
	fresh := task("op_new", "list")
	fresh.Path = "."

	scope := ts.URL + "\x00" + device
	connect := func() *localagent.ReceiptStore {
		t.Helper()
		store, err := localagent.OpenReceiptStore(state)
		if err != nil {
			t.Fatal(err)
		}
		ex := &localagent.Executor{Guard: guard, Store: store}
		c := &localagent.Carrier{BaseURL: ts.URL, Device: device, Token: token}
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_ = c.RunStream(ctx, ex)
		for i := 0; i < 200; i++ {
			q.mu.Lock()
			finished := q.streams[device] == nil
			q.mu.Unlock()
			if finished {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		return store
	}

	connect()
	oldView, _ := q.scopedOperation("op_old", "sess", "companion")
	if oldView.Status != "completed" {
		t.Fatalf("a finished command stayed %q after its artifact upload failed", oldView.Status)
	}
	if oldView.ArtifactsPending != 1 {
		t.Fatalf("artifacts_pending = %d, want 1", oldView.ArtifactsPending)
	}
	if uploads.Load() != 1 {
		t.Fatalf("uploads = %d, want 1 attempt", uploads.Load())
	}

	// The file is gone now, and the same device queues another task.
	if err := os.Rename(file, file+".moved"); err != nil {
		t.Fatal(err)
	}
	mustEnqueue(t, q, fresh, device, time.Minute)
	store := connect()
	freshView, _ := q.scopedOperation("op_new", "sess", "companion")
	if freshView.Status != "completed" {
		t.Fatalf("next task never ran while the old artifact was missing: %q", freshView.Status)
	}
	if after, _ := q.scopedOperation("op_old", "sess", "companion"); after.Status != "completed" || after.CompletedAt == nil || !after.CompletedAt.Equal(*oldView.CompletedAt) {
		t.Fatalf("old operation changed: %+v", after)
	}
	if got := len(store.ArtifactsPendingFor(scope)); got != 1 {
		t.Fatalf("artifact retry queue = %d, want the one owed attachment", got)
	}

	// Restore the original file: the only work left is delivering its bytes.
	if err := os.Rename(file+".moved", file); err != nil {
		t.Fatal(err)
	}
	acceptUploads.Store(true)
	before := uploads.Load()
	store = connect()
	if uploads.Load() <= before {
		t.Fatal("restoring the file did not retry the artifact upload")
	}
	if got := len(store.ArtifactsPendingFor(scope)); got != 0 {
		t.Fatalf("artifact retry queue still holds %d receipts after a successful upload", got)
	}
	after, _ := q.scopedOperation("op_old", "sess", "companion")
	if after.Status != "completed" || after.CompletedAt == nil || !after.CompletedAt.Equal(*oldView.CompletedAt) {
		t.Fatalf("retry delivered the command again instead of only its attachment: %+v", after)
	}
}
