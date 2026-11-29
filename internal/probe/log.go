package probe

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Log owns a session file's durable writes and keeps them off the caller's path.
//
// Every append used to marshal its record and fsync it while the turn held the
// session lock. Handing the encoded record to a writer goroutine keeps the file's
// order intact - records are appended in the order they were accepted - and takes the
// fsync out of the turn.
//
// What that trades away is timing: Notify means the record is accepted, not that it
// reached the disk. WaitDurable is the way back to a real answer, and the turn
// settlement path uses it before reporting a turn as saved.
type Log struct {
	file *os.File

	mu      sync.Mutex
	failure error
	closed  bool
	// accepted counts records handed to the writer; written counts those that have
	// been through Write and Sync. Both are monotonic across the log's lifetime so a
	// barrier can name a position instead of a wall-clock deadline.
	accepted int64
	written  int64

	records chan logItem
	done    chan struct{}
}

// logItem is one queued write, or one durability barrier when barrier is non-nil.
type logItem struct {
	seq     int64
	data    []byte
	barrier bool
}

const (
	// logBuffer bounds how far the writer may fall behind, in records.
	logBuffer = 1024
	// logBatchMax bounds how many records one write covers.
	logBatchMax = 256
	// logBatchBytes bounds how many bytes one write covers. Records are joined before
	// being written, so without this several individually legal records could be
	// refused as one oversized batch; the writer splits them instead.
	logBatchBytes = 4 << 20
	// logRecordMax is the single-record ceiling, unchanged from the synchronous
	// implementation, so a record that fit before still fits.
	logRecordMax = 16 << 20
	// durablePoll is how often a waiter re-reads the written counter. Waiting on a
	// condition variable would need a goroutine per waiter to keep honouring the
	// caller's context; a short poll keeps cancellation immediate and leaks nothing.
	durablePoll = 3 * time.Millisecond
)

// NewLog starts the writer for a session file.
func NewLog(file *os.File) *Log {
	l := &Log{file: file, records: make(chan logItem, logBuffer), done: make(chan struct{})}
	go l.run()
	return l
}

func (l *Log) run() {
	defer close(l.done)
	for {
		item, ok := <-l.records
		if !ok {
			return
		}
		if item.barrier {
			// The queue is FIFO, so everything accepted before this point has already
			// been written by the time the barrier is reached.
			continue
		}
		batch := make([][]byte, 1, logBatchMax)
		batch[0] = item.data
		last := item.seq
		bytes := len(item.data)
		drained := false
	drain:
		for len(batch) < logBatchMax && bytes < logBatchBytes {
			select {
			case more, open := <-l.records:
				if !open {
					drained = true
					break drain
				}
				if more.barrier {
					// Writing first and then letting the barrier pass would make the
					// barrier lie, so the batch goes out before the barrier is honoured.
					if err := l.write(batch); err != nil {
						l.setFailure(err)
						l.markWritten(last)
						l.drainAfterFailure()
						return
					}
					l.markWritten(last)
					continue
				}
				batch = append(batch, more.data)
				bytes += len(more.data)
				last = more.seq
			default:
				break drain
			}
		}
		if err := l.write(batch); err != nil {
			l.setFailure(err)
			l.markWritten(last)
			l.drainAfterFailure()
			return
		}
		l.markWritten(last)
		if drained {
			return
		}
	}
}

// drainAfterFailure discards what is still queued. The session is failing: reporting
// the first error is more useful than a cascade from every later record.
func (l *Log) drainAfterFailure() {
	for range l.records {
	}
}

func (l *Log) write(batch [][]byte) error {
	if l.file == nil {
		return nil
	}
	total := 0
	for _, data := range batch {
		if len(data) >= logRecordMax {
			return errors.New("session record exceeds 16 MiB limit")
		}
		total += len(data)
	}
	joined := make([]byte, 0, total)
	for _, data := range batch {
		joined = append(joined, data...)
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

func (l *Log) markWritten(seq int64) {
	l.mu.Lock()
	if seq > l.written {
		l.written = seq
	}
	l.mu.Unlock()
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

// Notify accepts one encoded record for writing and reports its position.
//
// The bytes are already complete, so the writer never touches caller state and the
// ordering on disk is exactly the ordering of accepted appends. A full queue is
// reported instead of waited on: the writer is a whole disk-flush behind, and a
// session that blocks its turn on fsync is what this type exists to avoid.
func (l *Log) Notify(data []byte) (int64, error) {
	if l == nil {
		return 0, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failure != nil {
		return 0, l.failure
	}
	if l.closed {
		return 0, errors.New("session log is closed")
	}
	select {
	case l.records <- logItem{seq: l.accepted + 1, data: data}:
		l.accepted++
		return l.accepted, nil
	default:
		return 0, errors.New("session log is too far behind to accept more records")
	}
}

// WaitDurable blocks until every record accepted at or before seq has been written
// and synced, the log fails, or the context is done.
//
// A timeout means the outcome is unknown, not that the record was not written: the
// writer may still be inside the same fsync. A caller must not resubmit on timeout.
func (l *Log) WaitDurable(ctx context.Context, seq int64) error {
	if l == nil || seq <= 0 {
		return nil
	}
	for {
		l.mu.Lock()
		written, failure, closed := l.written, l.failure, l.closed
		l.mu.Unlock()
		if failure != nil {
			return failure
		}
		if written >= seq {
			return nil
		}
		if closed {
			return errors.New("session log is closed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(durablePoll):
		}
	}
}

// Barrier waits until everything accepted so far is durable.
func (l *Log) Barrier(ctx context.Context) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	target := l.accepted
	l.mu.Unlock()
	return l.WaitDurable(ctx, target)
}

// Accepted reports the position of the last accepted record.
func (l *Log) Accepted() int64 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.accepted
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
		err = joinErrors(err, l.file.Sync())
		err = joinErrors(err, l.file.Close())
	}
	return err
}

func joinErrors(a, b error) error {
	if b == nil {
		return a
	}
	if a == nil {
		return b
	}
	return errors.Join(a, b)
}
