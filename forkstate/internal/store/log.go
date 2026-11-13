package store

import (
	"bufio"
	"bytes"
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
//
// The sidecar lock file has a stable inode. The event file is opened only
// while that lock is held, allowing atomic replacement without leaving
// existing Log handles attached to an obsolete event-file descriptor.
type Log struct {
	mu       sync.Mutex
	path     string
	lockFile *os.File
	file     *os.File
	events   []engine.Event
	failed   bool
	closed   bool

	// Optional failure-injection hooks used by tests.
	writeFn func([]byte) (int, error)
	syncFn  func() error
}

// VerifyHistory verifies the persisted sidecar history hash when present.
// Existing logs created before sidecar hashes were introduced return an
// explicit missing-integrity error.
func (l *Log) VerifyHistory() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return fmt.Errorf("event log is closed")
	}
	if err := l.acquireLock(); err != nil {
		return fmt.Errorf("lock event log for history verification: %w", err)
	}
	defer func() {
		_ = l.releaseLock()
	}()

	if err := l.openEventFile(); err != nil {
		return err
	}
	defer func() {
		if err := l.closeEventFile(); err != nil {
			l.failed = true
		}
	}()
	if err := l.load(); err != nil {
		return err
	}

	return l.verifyPersistedHistoryHash()
}

// OpenLog opens an existing event log or creates a new one.
func OpenLog(path string) (*Log, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve event log path: %w", err)
	}
	absolute = filepath.Clean(absolute)

	if err := os.MkdirAll(filepath.Dir(absolute), 0755); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	canonical, err := canonicalPath(absolute)
	if err != nil {
		return nil, fmt.Errorf("canonicalize event log path: %w", err)
	}

	lockFile, err := os.OpenFile(canonical+".lock", os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open event log lock: %w", err)
	}

	log := &Log{
		path:     canonical,
		lockFile: lockFile,
		events:   make([]engine.Event, 0),
	}

	if err := log.acquireLock(); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("lock event log during open: %w", err)
	}

	eventFile, openErr := os.OpenFile(canonical, os.O_CREATE|os.O_RDWR, 0644)
	if openErr == nil {
		log.file = eventFile
		openErr = log.load()
	}

	var closeErr error
	if eventFile != nil {
		closeErr = eventFile.Close()
		log.file = nil
	}

	unlockErr := log.releaseLock()

	if err := errors.Join(openErr, closeErr, unlockErr); err != nil {
		_ = lockFile.Close()
		return nil, fmt.Errorf("initialize event log: %w", err)
	}

	return log, nil
}

func (l *Log) acquireLock() error {
	if l.closed || l.lockFile == nil {
		return fmt.Errorf("event log is closed")
	}
	return syscall.Flock(int(l.lockFile.Fd()), syscall.LOCK_EX)
}

func (l *Log) releaseLock() error {
	if l.lockFile == nil {
		return fmt.Errorf("event log lock is closed")
	}
	return syscall.Flock(int(l.lockFile.Fd()), syscall.LOCK_UN)
}

func (l *Log) openEventFile() error {
	file, err := os.OpenFile(l.path, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return fmt.Errorf("open event log: %w", err)
	}
	l.file = file
	return nil
}

func (l *Log) closeEventFile() error {
	if l.file == nil {
		return nil
	}

	file := l.file
	l.file = nil

	if err := file.Close(); err != nil {
		return fmt.Errorf("close event log: %w", err)
	}
	return nil
}

// load replaces the in-memory history with the current file contents.
// The caller must hold the Log mutex and stable sidecar lock.
//
// A newline-terminated record is committed. An incomplete trailing record
// is discarded, while malformed complete records remain fatal corruption.
func (l *Log) load() error {
	if l.file == nil {
		return fmt.Errorf("event log file is not open")
	}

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

		record := pending[:len(pending)-1]
		if len(record) > 0 && record[len(record)-1] == '\r' {
			record = record[:len(record)-1]
		}

		event, err := decodeEvent(record)
		if err != nil {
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

func decodeEvent(record []byte) (engine.Event, error) {
	decoder := json.NewDecoder(bytes.NewReader(record))
	decoder.DisallowUnknownFields()

	var event engine.Event
	if err := decoder.Decode(&event); err != nil {
		return engine.Event{}, err
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return engine.Event{}, fmt.Errorf("multiple JSON values in event record")
		}
		return engine.Event{}, err
	}

	return event, nil
}

func canonicalPath(path string) (string, error) {
	directory := filepath.Dir(path)
	canonicalDirectory, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve event log directory: %w", err)
	}

	canonical := filepath.Join(canonicalDirectory, filepath.Base(path))
	if resolved, err := filepath.EvalSymlinks(canonical); err == nil {
		return filepath.Clean(resolved), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("resolve event log: %w", err)
	}

	return filepath.Clean(canonical), nil
}

// AppendPrepared serializes event preparation and durable append.
// The callback receives the latest history and the next local sequence.
func (l *Log) AppendPrepared(
	prepare func([]engine.Event, uint64) (engine.Event, error),
) (result engine.Event, retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return engine.Event{}, fmt.Errorf("event log is closed")
	}
	if l.failed {
		return engine.Event{}, fmt.Errorf("event log is in a failed state; reopen it")
	}
	if prepare == nil {
		return engine.Event{}, fmt.Errorf("event preparation callback is nil")
	}

	if err := l.acquireLock(); err != nil {
		return engine.Event{}, fmt.Errorf("lock event log for append: %w", err)
	}

	defer func() {
		closeErr := l.closeEventFile()
		unlockErr := l.releaseLock()

		if closeErr != nil || unlockErr != nil {
			l.failed = true
		}

		if closeErr != nil {
			closeErr = fmt.Errorf("close event log after append: %w", closeErr)
		}
		if unlockErr != nil {
			unlockErr = fmt.Errorf("unlock event log after append: %w", unlockErr)
		}

		retErr = errors.Join(retErr, closeErr, unlockErr)
	}()

	if err := l.openEventFile(); err != nil {
		return engine.Event{}, err
	}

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

	write := l.file.Write
	if l.writeFn != nil {
		write = l.writeFn
	}

	n, err := write(data)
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

	sync := l.file.Sync
	if l.syncFn != nil {
		sync = l.syncFn
	}
	if err := sync(); err != nil {
		l.failed = true
		return engine.Event{}, fmt.Errorf("sync event log: %w", err)
	}

	l.events = append(l.events, event)
	if err := l.persistHistoryHash(); err != nil {
		l.failed = true
		return event, fmt.Errorf("persist event history hash: %w", err)
	}
	return event, nil
}

// ReplaceEvents atomically replaces the complete event history.
//
// The replacement is written and synced to a temporary file before rename.
// The stable sidecar lock prevents other handles and processes from observing
// or modifying the log during publication.
func (l *Log) ReplaceEvents(events []engine.Event) (retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return fmt.Errorf("event log is closed")
	}
	if l.failed {
		return fmt.Errorf("event log is in a failed state; reopen it")
	}

	for i, event := range events {
		expected := uint64(i) + 1
		if event.Sequence != expected {
			return fmt.Errorf(
				"invalid event sequence at index %d: expected %d, got %d",
				i,
				expected,
				event.Sequence,
			)
		}
	}

	if err := l.acquireLock(); err != nil {
		return fmt.Errorf("lock event log for replacement: %w", err)
	}

	defer func() {
		if err := l.releaseLock(); err != nil {
			l.failed = true
			retErr = errors.Join(
				retErr,
				fmt.Errorf("unlock event log after replacement: %w", err),
			)
		}
	}()

	directory := filepath.Dir(l.path)

	temporary, err := os.CreateTemp(directory, ".events-replacement-*")
	if err != nil {
		return fmt.Errorf("create replacement event log: %w", err)
	}

	temporaryPath := temporary.Name()
	published := false

	defer func() {
		if !published {
			_ = os.Remove(temporaryPath)
		}
	}()

	if err := temporary.Chmod(0644); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set replacement event log permissions: %w", err)
	}

	for _, event := range events {
		data, err := json.Marshal(event)
		if err != nil {
			_ = temporary.Close()
			return fmt.Errorf("encode replacement event: %w", err)
		}

		data = append(data, '\n')

		n, err := temporary.Write(data)
		if err != nil {
			_ = temporary.Close()
			return fmt.Errorf("write replacement event: %w", err)
		}
		if n != len(data) {
			_ = temporary.Close()
			return fmt.Errorf(
				"incomplete replacement event write: wrote %d of %d bytes",
				n,
				len(data),
			)
		}
	}

	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync replacement event log: %w", err)
	}

	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close replacement event log: %w", err)
	}

	if err := os.Rename(temporaryPath, l.path); err != nil {
		return fmt.Errorf("publish replacement event log: %w", err)
	}
	published = true

	l.events = append([]engine.Event(nil), events...)

	directoryFile, err := os.Open(directory)
	if err != nil {
		l.failed = true
		return fmt.Errorf("open event log directory for sync: %w", err)
	}

	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()

	if syncErr != nil || closeErr != nil {
		l.failed = true
		return fmt.Errorf(
			"sync replacement event log directory: %w",
			errors.Join(syncErr, closeErr),
		)
	}

	if err := l.persistHistoryHash(); err != nil {
		l.failed = true
		return fmt.Errorf("persist replacement history hash: %w", err)
	}

	return nil
}

// Append adds an event whose sequence must match the latest history.
func (l *Log) Append(event engine.Event) error {
	_, err := l.AppendPrepared(func(_ []engine.Event, next uint64) (engine.Event, error) {
		if event.Sequence != next {
			return engine.Event{}, fmt.Errorf(
				"invalid event sequence: expected %d, got %d",
				next,
				event.Sequence,
			)
		}
		return event, nil
	})
	return err
}

// ReadEvents refreshes the history from disk and returns a copy.
func (l *Log) ReadEvents() (events []engine.Event, retErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return nil, fmt.Errorf("event log is closed")
	}

	if err := l.acquireLock(); err != nil {
		return nil, fmt.Errorf("lock event log for reading: %w", err)
	}

	defer func() {
		closeErr := l.closeEventFile()
		unlockErr := l.releaseLock()

		if closeErr != nil || unlockErr != nil {
			l.failed = true
			events = nil
		}

		if closeErr != nil {
			closeErr = fmt.Errorf("close event log after reading: %w", closeErr)
		}
		if unlockErr != nil {
			unlockErr = fmt.Errorf("unlock event log after reading: %w", unlockErr)
		}

		retErr = errors.Join(retErr, closeErr, unlockErr)
	}()

	if err := l.openEventFile(); err != nil {
		return nil, err
	}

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

// Close closes the stable lock file.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return nil
	}

	l.closed = true

	if err := l.lockFile.Close(); err != nil {
		return fmt.Errorf("close event log lock: %w", err)
	}

	l.lockFile = nil
	return nil
}

func (l *Log) historyHashPath() string {
	return l.path + ".sha256"
}

func (l *Log) persistHistoryHash() error {
	historyHash, err := engine.HistoryHash(l.events)
	if err != nil {
		return err
	}
	data := []byte(historyHash + "\n")
	directory := filepath.Dir(l.historyHashPath())
	temporary, err := os.CreateTemp(directory, ".history-hash-*")
	if err != nil {
		return fmt.Errorf("create history hash: %w", err)
	}
	temporaryPath := temporary.Name()
	published := false
	defer func() {
		if !published {
			_ = os.Remove(temporaryPath)
		}
	}()

	if err := temporary.Chmod(0644); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("set history hash permissions: %w", err)
	}
	n, err := temporary.Write(data)
	if err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write history hash: %w", err)
	}
	if n != len(data) {
		_ = temporary.Close()
		return io.ErrShortWrite
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync history hash: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close history hash: %w", err)
	}
	if err := os.Rename(temporaryPath, l.historyHashPath()); err != nil {
		return fmt.Errorf("publish history hash: %w", err)
	}
	published = true

	directoryFile, err := os.Open(directory)
	if err != nil {
		return fmt.Errorf("open history hash directory: %w", err)
	}
	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()
	if syncErr != nil || closeErr != nil {
		return fmt.Errorf("sync history hash directory: %w", errors.Join(syncErr, closeErr))
	}
	return nil
}

func (l *Log) verifyPersistedHistoryHash() error {
	data, err := os.ReadFile(l.historyHashPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("persisted history hash is missing")
		}
		return fmt.Errorf("read persisted history hash: %w", err)
	}
	expected := string(bytes.TrimSpace(data))
	if err := engine.VerifyHistory(l.events, expected); err != nil {
		return err
	}
	return nil
}
