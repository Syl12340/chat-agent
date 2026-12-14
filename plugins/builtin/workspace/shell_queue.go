package workspace

import (
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	shellQueueLimit = 8
	shellLogLimit   = 2 << 20
	shellLogRecords = 24
)

// The namespace worker runs at most two distinct read-only sessions at a time.
// Writers and other backends stay exclusive. Never let readers pass a writer.
func (j *shellJobs) canDispatch(job *liveShellJob) bool {
	running := 0
	for _, other := range j.active {
		if !other.started {
			continue
		}
		running++
		if !job.shared || !other.shared || other.session == job.session || running >= 2 {
			return false
		}
	}
	return !j.closed
}

func (j *shellJobs) scheduleLocked() {
	for i := 0; i < len(j.queue); {
		next := j.queue[i]
		if !j.canDispatch(next) {
			if !next.shared {
				// A writer is an exclusive barrier: no reader behind it may pass.
				return
			}
			// A reader may only be waiting on its own session or on both shared slots.
			// Another session's reader can still take a free slot without passing a
			// writer, so keep scanning instead of blocking the whole queue on the head.
			i++
			continue
		}
		j.queue = append(j.queue[:i], j.queue[i+1:]...)
		next.started = true
		close(next.ready)
	}
}

func (j *shellJobs) finishLocked(id string, job *liveShellJob) {
	delete(j.active, id)
	for i, queued := range j.queue {
		if queued == job {
			j.queue = append(j.queue[:i], j.queue[i+1:]...)
			break
		}
	}
	j.scheduleLocked()
}

// Only spill text beyond the normal in-memory prefix. Files are kept beside
// private receipts, never under a directory writable by the command.
type shellSpool struct {
	path    string
	file    *os.File
	n       int
	pending []byte
	stopped bool
}

func (b *shellSpool) stop() {
	if b.file != nil {
		_ = b.file.Close()
		b.file = nil
	}
	b.stopped = true
}

func (b *shellSpool) appendBytes(prefix *cappedOutput, data []byte) {
	if b.path == "" || b.stopped || prefix.total+len(data) <= shellCapture {
		return
	}
	if b.file == nil {
		f, err := os.OpenFile(b.path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if err != nil {
			b.stopped = true
			return
		}
		b.file = f
		b.writeText(prefix.buf)
	}
	if !b.stopped {
		b.writeText(data)
	}
}

func (b *shellSpool) writeText(data []byte) {
	if len(b.pending) > 0 {
		data = append(b.pending, data...)
		b.pending = nil
	}
	remaining := shellLogLimit - b.n
	if remaining <= 0 {
		b.stop()
		return
	}
	chunk := data[:min(len(data), remaining)]
	full := len(chunk)
	for i := len(chunk) - 1; i >= max(0, len(chunk)-utf8.UTFMax); i-- {
		if utf8.RuneStart(chunk[i]) {
			if !utf8.FullRune(chunk[i:]) {
				b.pending = append(b.pending, chunk[i:]...)
				full = i
			}
			break
		}
	}
	// The ordinary receipt provides a sanitized fallback for binary output.
	if !utf8.Valid(chunk[:full]) {
		b.stop()
		return
	}
	n, err := b.file.Write(chunk[:full])
	b.n += n
	if err != nil || n != full || len(data) >= remaining {
		b.stop()
	}
}

func (j *shellJobs) purgeLogs(id string) {
	for _, suffix := range []string{".stdout", ".stderr"} {
		path := filepath.Join(j.dir, id+suffix)
		if _, err := os.Lstat(path); err == nil {
			_ = os.Remove(path)
		}
	}
}

// Use absolute byte cursors with a fixed-size read, even near the end of a
// large log. An expired or invalid log falls back to the prefix and tail.
func (j *shellJobs) logPage(id, suffix string, offset, total int, prefix string) (string, int, bool) {
	if total <= shellCapture {
		return prefix, 0, false
	}
	f, err := os.Open(filepath.Join(j.dir, id+suffix))
	if err != nil {
		return prefix, 0, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= shellCapture || info.Size() > shellLogLimit {
		return prefix, 0, false
	}
	size := int(info.Size())
	start := min(offset, size)
	if start < 0 {
		start = 0
	}
	buf := make([]byte, min(4104, size-start))
	n, err := f.ReadAt(buf, int64(start))
	if err != nil && err != io.EOF {
		return prefix, 0, false
	}
	return liveShellText(buf[:n]), start, size >= total
}

func (j *shellJobs) pageLogs(id string, out *shellResult, stdoutOffset, stderrOffset int) {
	if !out.Truncated {
		return
	}
	var fullOut, fullErr bool
	out.Stdout, out.outBase, fullOut = j.logPage(id, ".stdout", stdoutOffset, out.StdoutBytes, out.Stdout)
	out.Stderr, out.errBase, fullErr = j.logPage(id, ".stderr", stderrOffset, out.StderrBytes, out.Stderr)
	if (fullOut || fullErr) && (fullOut || out.StdoutBytes <= shellCapture) && (fullErr || out.StderrBytes <= shellCapture) {
		out.Truncated = false
	}
}
