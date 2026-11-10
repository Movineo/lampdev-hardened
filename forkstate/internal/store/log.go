package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/Movineo/forkstate/internal/engine"
)

const maxEventSize = 4 * 1024 * 1024

// Log stores an append-only sequence of execution events.
type Log struct {
	mu      sync.Mutex
	file    *os.File
	events  []engine.Event
	failed  bool
	writeFn func([]byte) (int, error)
	syncFn  func() error
}

// OpenLog opens an existing event log or creates a new one.
func OpenLog(path string) (*Log, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open event log: %w", err)
	}

	log := &Log{
		file:    file,
		events:  make([]engine.Event, 0),
		writeFn: file.Write,
		syncFn:  file.Sync,
	}

	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, fmt.Errorf("lock event log: %w", err)
	}

	loadErr := log.load()
	unlockErr := syscall.Flock(int(file.Fd()), syscall.LOCK_UN)

	if loadErr != nil {
		file.Close()
		return nil, loadErr
	}
	if unlockErr != nil {
		file.Close()
		return nil, fmt.Errorf("unlock event log: %w", unlockErr)
	}

	return log, nil
}

// load replaces the in-memory history with the current file contents.
// The caller must hold the Log mutex and an exclusive file lock.
//
// A newline-terminated record is committed. An incomplete trailing record
// is discarded, while malformed complete records remain fatal corruption.
func (l *Log) load() error {
	if _, err := l.file.Seek(0, 0); err != nil {
		return fmt.Errorf("rewind event log: %w", err)
	}

	events := make([]engine.Event, 0)
	reader := bufio.NewReaderSize(l.file, 64*1024)

	var expected uint64 = 1
	var validOffset int64
	var pending []byte

	for {
		chunk, readErr := reader.ReadSlice('\n')
		pending = append(pending, chunk...)

		if len(pending) > maxEventSize+1 {
			return fmt.Errorf("event log record exceeds maximum size of %d bytes", maxEventSize)
		}

		if readErr == bufio.ErrBufferFull {
			continue
		}

		if readErr == io.EOF {
			if len(pending) > 0 {
				// The final record has no terminating newline. Treat it as
				// an interrupted append and discard only this trailing fragment.
				if err := l.file.Truncate(validOffset); err != nil {
					return fmt.Errorf("truncate incomplete trailing event: %w", err)
				}
				if err := l.file.Sync(); err != nil {
					return fmt.Errorf("sync recovered event log: %w", err)
				}
			}
			break
		}

		if readErr != nil {
			return fmt.Errorf("read event log: %w", readErr)
		}

		// ReadSlice returned a newline-terminated record.
		record := pending[:len(pending)-1]
		if len(record) > 0 && record[len(record)-1] == '\r' {
			record = record[:len(record)-1]
		}

		var event engine.Event
		if err := json.Unmarshal(record, &event); err != nil {
			return fmt.Errorf("corrupted event log at sequence %d: %w", expected, err)
		}

		if event.Sequence != expected {
			return fmt.Errorf(
				"invalid event sequence: expected %d, got %d",
				expected,
				event.Sequence,
			)
		}

		events = append(events, event)
		expected++

		validOffset += int64(len(pending))
		pending = pending[:0]
	}

	l.events = events
	return nil
}

// AppendPrepared serializes event preparation and durable append.
// The callback receives the latest history and the next local sequence.
func (l *Log) AppendPrepared(
	prepare func([]engine.Event, uint64) (engine.Event, error),
) (result engine.Event, retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.failed {
		return engine.Event{}, fmt.Errorf("event log is in a failed state; reopen it")
	}
	if prepare == nil {
		return engine.Event{}, fmt.Errorf("event preparation callback is nil")
	}

	if err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_EX); err != nil {
		return engine.Event{}, fmt.Errorf("lock event log for append: %w", err)
	}

	defer func() {
		if err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN); err != nil {
			l.failed = true
			unlockErr := fmt.Errorf("unlock event log after append: %w", err)

			if retErr != nil {
				retErr = errors.Join(retErr, unlockErr)
			} else {
				retErr = unlockErr
			}
		}
	}()

	if err := l.load(); err != nil {
		return engine.Event{}, err
	}

	next := uint64(len(l.events)) + 1
	event, err := prepare(append([]engine.Event(nil), l.events...), next)
	if err != nil {
		return engine.Event{}, err
	}

	if event.Sequence != next {
		return engine.Event{}, fmt.Errorf(
			"prepared event has sequence %d; expected %d",
			event.Sequence,
			next,
		)
	}

	data, err := json.Marshal(event)
	if err != nil {
		return engine.Event{}, fmt.Errorf("encode event: %w", err)
	}
	data = append(data, '\n')

	if _, err := l.file.Seek(0, 2); err != nil {
		return engine.Event{}, fmt.Errorf("seek event log end: %w", err)
	}

	n, err := l.writeFn(data)
	if err != nil {
		l.failed = true
		return engine.Event{}, fmt.Errorf("write event: %w", err)
	}
	if n != len(data) {
		l.failed = true
		return engine.Event{}, fmt.Errorf(
			"incomplete event write: wrote %d of %d bytes",
			n,
			len(data),
		)
	}
	if err := l.syncFn(); err != nil {
		l.failed = true
		return engine.Event{}, fmt.Errorf("sync event log: %w", err)
	}

	l.events = append(l.events, event)
	return event, nil
}

// Append adds an event whose sequence must match the latest history.
func (l *Log) Append(event engine.Event) error {
	_, err := l.AppendPrepared(func(_ []engine.Event, next uint64) (engine.Event, error) {
		if event.Sequence != next {
			return engine.Event{}, fmt.Errorf("invalid event sequence: expected %d, got %d", next, event.Sequence)
		}
		return event, nil
	})
	return err
}

// ReadEvents refreshes the history from disk and returns a copy.
func (l *Log) ReadEvents() (events []engine.Event, retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_EX); err != nil {
		return nil, fmt.Errorf("lock event log for reading: %w", err)
	}

	defer func() {
		if err := syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN); err != nil {
			l.failed = true
			events = nil

			unlockErr := fmt.Errorf("unlock event log after reading: %w", err)
			if retErr != nil {
				retErr = errors.Join(retErr, unlockErr)
			} else {
				retErr = unlockErr
			}
		}
	}()

	if err := l.load(); err != nil {
		return nil, err
	}

	return append([]engine.Event(nil), l.events...), nil
}

// Events returns the most recently loaded history.
// Use ReadEvents to observe changes made through other handles or processes.
func (l *Log) Events() []engine.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]engine.Event(nil), l.events...)
}

// Close closes the underlying event log file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Close()
}
