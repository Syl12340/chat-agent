package workspace

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chat-agent/internal/probe"
)

func TestSharedArtifactKeepsOriginalBytes(t *testing.T) {
	root := t.TempDir()
	p, err := New(root, t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "result.txt")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt, err := p.share(probe.ToolContext(t.Context(), "session", "", "", ""), []byte(`{"workspace":"server","path":"result.txt"}`))
	if err != nil || !strings.Contains(receipt.Output, "snapshot=1") {
		t.Fatalf("invalid snapshot receipt: %v %s", err, receipt.Output)
	}
	_, digest, err := SnapshotDownload(root, "result.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := p.OpenArtifact("session", digest)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	data, err := io.ReadAll(file)
	if err != nil || string(data) != "before" {
		t.Fatalf("snapshot changed: %v %q", err, data)
	}
	if _, err := p.OpenArtifact("another", digest); !os.IsNotExist(err) {
		t.Fatalf("artifact available outside its session: %v", err)
	}
}

func TestRetainsReceiptBeyondOutputLimit(t *testing.T) {
	jobs := shellJobs{dir: t.TempDir()}
	now := time.Now()
	for i := range shellOutputRecords {
		id := fmt.Sprintf("job-%d", i)
		record := shellRecord{Session: "session", Updated: now, Result: shellResult{Status: "succeeded", Stdout: strings.Repeat("a", 2048)}}
		if err := jobs.save(id, record); err != nil {
			t.Fatal(err)
		}
		stamp := now.Add(time.Duration(i) * time.Second)
		if err := os.Chtimes(filepath.Join(jobs.dir, id+".json"), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	if err := jobs.prepare(); err != nil {
		t.Fatal(err)
	}
	old, err := jobs.read("job-0")
	if err != nil || old.Result.Status != "succeeded" || old.Result.Stdout != "" || !old.Result.Truncated {
		t.Fatalf("old operation must remain queryable after output eviction: %+v %v", old, err)
	}
}
