package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A session already running a read-only job used to block the whole queue when its
// own second reader was at the head. Another session's reader must still take the
// free shared slot; a writer at the head stays an exclusive barrier.
func TestShellQueueSharedDoesNotBlockOtherSessionShared(t *testing.T) {
	makeJob := func(session string, reader bool) *liveShellJob {
		return &liveShellJob{ready: make(chan struct{}), session: session, shared: reader}
	}
	running := makeJob("a", true)
	running.started = true
	a2, b := makeJob("a", true), makeJob("b", true)
	j := shellJobs{active: map[string]*liveShellJob{"1": running}, queue: []*liveShellJob{a2, b}}
	j.scheduleLocked()
	if a2.started {
		t.Fatal("a same-session reader ran beside its own running reader")
	}
	if !b.started {
		t.Fatal("another session's reader was blocked behind the same-session head")
	}

	writer, c := makeJob("c", false), makeJob("c", true)
	j2 := shellJobs{active: map[string]*liveShellJob{"1": running}, queue: []*liveShellJob{writer, c}}
	j2.scheduleLocked()
	if writer.started || c.started {
		t.Fatal("a reader passed a waiting writer")
	}
}

// A negative offset used to reach ReadAt as a negative position and fail the page.
func TestShellQueueLogPageNegativeOffsetClamped(t *testing.T) {
	dir := t.TempDir()
	j := shellJobs{dir: dir}
	content := strings.Repeat("x", shellCapture+1024)
	if err := os.WriteFile(filepath.Join(dir, "job.stdout"), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	page, start, complete := j.logPage("job", ".stdout", -100, len(content), "prefix")
	if start != 0 {
		t.Fatalf("start = %d, want 0", start)
	}
	if len(page) == 0 || !strings.HasPrefix(page, "xxx") {
		t.Fatalf("page was not read from the beginning: %q", page[:min(len(page), 40)])
	}
	if !complete {
		t.Fatal("a page that reached the end was not reported complete")
	}
}

// Once the spool is full, the remaining byte count is negative. Slicing by it used to
// panic; the writer must stop instead.
func TestShellQueueWriteTextOverLimitNoPanic(t *testing.T) {
	b := &shellSpool{n: shellLogLimit}
	b.writeText([]byte("one more line"))
	if !b.stopped {
		t.Fatal("the spool did not stop at the log limit")
	}
	b.writeText([]byte("and another"))
	if !b.stopped {
		t.Fatal("the stopped spool accepted more text")
	}
}
