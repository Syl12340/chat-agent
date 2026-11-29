package probe

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

// Log owns a session file's durable writes and keeps them off the caller's path.
//
// Every append used to marshal its record and fsync it while the turn held the
// session lock. That is why the lock had to cover a whole turn: a shorter hold would
// let two appends interleave their writes. Handing the record to a writer goroutine
// keeps the file's order intact - the records are appended in the order they were
// accepted - and takes the fsync out of the turn.
//
// What this trades away is timing: a commit no longer means the bytes reached the
// disk. A crash can lose the last few records that were accepted. Close flushes them,
// so an ordinary shutdown loses nothing, and a turn that reports success still has
// its record accepted in order.
type Log struct {
	file *os.File

	mu      sync.Mutex
	failure error
	closed  bool

	records chan []byte
	done    chan struct{}
}

// logBuffer bounds how far the writer may fall behind. A session accepts one record
// per append; a backlog this deep means the disk is losing ground, and refusing is
// better than growing without limit.
const logBuffer = 1024

// logBatchMax bounds how many queued records one write covers. Records are appended
// as JSONL, so joining them is just concatenation and the file keeps one record per
// line.
const logBatchMax = 256

// NewLog starts the writer for a session file.
func NewLog(file *os.File) *Log {
	l := &Log{file: file, records: make(chan []byte, logBuffer), done: make(chan struct{})}
	go l.run()
	return l
}

func (l *Log) run() {
	defer close(l.done)
	for {
		data, ok := <-l.records
		if !ok {
			return
		}
		// Take everything already queued in the same write. One fsync per record is
		// what made the caller wait in the first place; doing it per batch keeps the
		// durability an ordinary shutdown needs without paying it N times for a burst
		// of appends.
		batch := make([][]byte, 1, logBatchMax)
		batch[0] = data
		drained := false
	drain:
		for len(batch) < logBatchMax {
			select {
			case more, open := <-l.records:
				if !open {
					drained = true
					break drain
				}
				batch = append(batch, more)
			default:
				break drain
			}
		}
		if err := l.write(batch); err != nil {
			l.setFailure(err)
			// Drain without writing: the session is now failing, and reporting the
			// first error is more useful than a cascade from every later record.
			for range l.records {
			}
			return
		}
		if drained {
			return
		}
	}
}

func (l *Log) write(batch [][]byte) error {
	if l.file == nil {
		return nil
	}
	total := 0
	for _, data := range batch {
		total += len(data)
	}
	joined := make([]byte, 0, total)
	for _, data := range batch {
		joined = append(joined, data...)
	}
	if len(joined) >= 16<<20 {
		return errors.New("session record exceeds 16 MiB limit")
	}
	n, err := l.file.Write(joined)
	if err == nil && n != len(joined) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = l.file.Sync()
	}
	if err != nil {
		return fmt.Errorf("persist session: %w", err)
	}
	return nil
}

func (l *Log) setFailure(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failure == nil {
		l.failure = err
	}
}

// Failure reports the first durable write that failed, so a caller can stop before
// accepting work it cannot keep.
func (l *Log) Failure() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failure
}

// Notify queues one encoded record for writing. The bytes are already complete, so
// the writer never touches caller state and the ordering on disk is exactly the
// ordering of accepted appends.
//
// The send happens under the same lock Close takes to shut the channel. Sending
// after unlocking would race a concurrent Close into a send on a closed channel,
// which panics rather than returning an error.
//
// A full queue is reported instead of waited on: the writer is a whole disk-flush
// behind, and a session that blocks its turn on fsync is what this type exists to
// avoid. The caller marks itself failing, so the pressure is visible where it is
// decided rather than swallowed here.
func (l *Log) Notify(data []byte) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failure != nil {
		return l.failure
	}
	if l.closed {
		return errors.New("session log is closed")
	}
	select {
	case l.records <- data:
		return nil
	default:
		return errors.New("session log is too far behind to accept more records")
	}
}

// Close stops accepting records, writes everything already queued, and closes the
// file. It is safe to call twice.
func (l *Log) Close() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		<-l.done
		return l.Failure()
	}
	l.closed = true
	close(l.records)
	l.mu.Unlock()
	<-l.done
	err := l.Failure()
	if l.file != nil {
		err = errors.Join(err, l.file.Close())
	}
	return err
}
