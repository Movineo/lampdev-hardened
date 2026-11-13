package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/Movineo/forkstate/internal/engine"
)

// LogTransaction provides coordinated access to a set of event logs.
// All participating logs remain locked until the callback returns.
type LogTransaction struct {
	events map[*Log][]engine.Event
	locked map[*Log]bool
}

// WithLogs acquires multiple event logs in deterministic path order,
// refreshes their histories, and executes fn while all locks are held.
func WithLogs(logs []*Log, fn func(*LogTransaction) error) (retErr error) {
	if fn == nil {
		return fmt.Errorf("transaction callback is nil")
	}
	if len(logs) == 0 {
		return fmt.Errorf("transaction requires at least one event log")
	}

	type entry struct {
		log  *Log
		path string
	}

	entries := make([]entry, 0, len(logs))
	seen := make(map[string]bool)

	for _, log := range logs {
		if log == nil {
			return fmt.Errorf("transaction contains a nil event log")
		}

		path, err := filepath.Abs(log.path)
		if err != nil {
			return fmt.Errorf("resolve event log path: %w", err)
		}
		path = filepath.Clean(path)

		if seen[path] {
			return fmt.Errorf("transaction contains duplicate event log path %q", path)
		}
		seen[path] = true

		entries = append(entries, entry{log: log, path: path})
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].path < entries[j].path
	})

	locked := make([]*Log, 0, len(entries))
	flocked := make([]*Log, 0, len(entries))

	defer func() {
		for i := len(flocked) - 1; i >= 0; i-- {
			log := flocked[i]
			if err := log.closeEventFile(); err != nil {
				log.failed = true
				retErr = errors.Join(retErr, fmt.Errorf("close event log %q: %w", log.path, err))
			}
			if err := log.releaseLock(); err != nil {
				log.failed = true
				retErr = errors.Join(retErr, fmt.Errorf("unlock event log %q: %w", log.path, err))
			}
		}

		for i := len(locked) - 1; i >= 0; i-- {
			locked[i].mu.Unlock()
		}
	}()

	for _, item := range entries {
		item.log.mu.Lock()
		locked = append(locked, item.log)

		if item.log.closed {
			return fmt.Errorf("event log %q is closed", item.log.path)
		}
		if item.log.failed {
			return fmt.Errorf("event log %q is in a failed state; reopen it", item.log.path)
		}
	}

	for _, item := range entries {
		if err := item.log.acquireLock(); err != nil {
			return fmt.Errorf("lock event log %q: %w", item.log.path, err)
		}
		flocked = append(flocked, item.log)

		if err := item.log.openEventFile(); err != nil {
			return fmt.Errorf("open event log %q: %w", item.log.path, err)
		}
		if err := item.log.load(); err != nil {
			return fmt.Errorf("load event log %q: %w", item.log.path, err)
		}
	}

	tx := &LogTransaction{
		events: make(map[*Log][]engine.Event, len(entries)),
		locked: make(map[*Log]bool, len(entries)),
	}

	for _, item := range entries {
		tx.events[item.log] = append([]engine.Event(nil), item.log.events...)
		tx.locked[item.log] = true
	}

	return fn(tx)
}

// Read returns a copy of a participating log's refreshed history.
func (tx *LogTransaction) Read(log *Log) ([]engine.Event, error) {
	if tx == nil || !tx.locked[log] {
		return nil, fmt.Errorf("event log is not part of this transaction")
	}
	return append([]engine.Event(nil), tx.events[log]...), nil
}

// Replace atomically publishes a complete replacement history.
// The transaction must own the log's mutex and sidecar lock.
func (tx *LogTransaction) Replace(log *Log, events []engine.Event) error {
	if tx == nil || !tx.locked[log] {
		return fmt.Errorf("event log is not part of this transaction")
	}

	for i, event := range events {
		expected := uint64(i) + 1
		if event.Sequence != expected {
			return fmt.Errorf(
				"invalid event sequence at index %d: expected %d, got %d",
				i, expected, event.Sequence,
			)
		}
	}

	directory := filepath.Dir(log.path)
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
			return fmt.Errorf("incomplete replacement event write: wrote %d of %d bytes", n, len(data))
		}
	}

	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync replacement event log: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close replacement event log: %w", err)
	}

	if err := os.Rename(temporaryPath, log.path); err != nil {
		return fmt.Errorf("publish replacement event log: %w", err)
	}
	published = true

	log.events = append([]engine.Event(nil), events...)
	tx.events[log] = append([]engine.Event(nil), events...)

	if err := log.persistHistoryHash(); err != nil {
		log.failed = true
		return fmt.Errorf("persist replacement history hash: %w", err)
	}

	directoryFile, err := os.Open(directory)
	if err != nil {
		log.failed = true
		return fmt.Errorf("open event log directory for sync: %w", err)
	}

	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()

	if syncErr != nil || closeErr != nil {
		log.failed = true
		return fmt.Errorf("sync replacement event log directory: %w", errors.Join(syncErr, closeErr))
	}

	return nil
}
