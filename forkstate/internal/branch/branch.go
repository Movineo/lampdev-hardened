package branch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/Movineo/forkstate/internal/engine"
	"github.com/Movineo/forkstate/internal/store"
)

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type Metadata struct {
	Version      int    `json:"version"`
	Name         string `json:"name"`
	Parent       string `json:"parent"`
	ForkSequence uint64 `json:"fork_sequence"`
	Archived     bool   `json:"archived,omitempty"`
}

type Branch struct {
	mu        sync.Mutex
	root      string
	metadata  Metadata
	baseState engine.State
	log       *store.Log
}

func Create(
	root string,
	name string,
	parent string,
	forkSequence uint64,
	baseState engine.State,
) (*Branch, error) {
	return createWithDirectorySync(
		root, name, parent, forkSequence, baseState, syncDirectory,
	)
}

func createWithDirectorySync(
	root string,
	name string,
	parent string,
	forkSequence uint64,
	baseState engine.State,
	syncDir func(string) error,
) (*Branch, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid branch name %q", name)
	}

	if parent != "" && !validName.MatchString(parent) {
		return nil, fmt.Errorf("invalid parent branch name %q", parent)
	}

	if baseState == nil {
		baseState = engine.State{}
	}

	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, fmt.Errorf("create branch root: %w", err)
	}

	destination := filepath.Join(root, name)

	temporary, err := os.MkdirTemp(root, ".branch-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary branch: %w", err)
	}
	defer os.RemoveAll(temporary)

	metadata := Metadata{
		Version:      1,
		Name:         name,
		Parent:       parent,
		ForkSequence: forkSequence,
	}

	if err := writeJSON(filepath.Join(temporary, "metadata.json"), metadata); err != nil {
		return nil, err
	}

	if err := writeJSON(filepath.Join(temporary, "base-state.json"), baseState.Clone()); err != nil {
		return nil, err
	}

	log, err := store.OpenLog(filepath.Join(temporary, "events.jsonl"))
	if err != nil {
		return nil, err
	}

	if err := log.Close(); err != nil {
		return nil, fmt.Errorf("close initial event log: %w", err)
	}

	eventFile, err := os.Open(filepath.Join(temporary, "events.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("open initial event log for sync: %w", err)
	}

	syncErr := eventFile.Sync()
	closeErr := eventFile.Close()

	if syncErr != nil || closeErr != nil {
		return nil, fmt.Errorf(
			"sync initial event log: %w",
			errors.Join(syncErr, closeErr),
		)
	}

	if err := syncDir(temporary); err != nil {
		return nil, fmt.Errorf("sync temporary branch directory: %w", err)
	}

	if err := unix.Renameat2(unix.AT_FDCWD, temporary, unix.AT_FDCWD, destination, unix.RENAME_NOREPLACE); err != nil {
		return nil, fmt.Errorf("publish branch: %w", err)
	}

	if err := syncDir(root); err != nil {
		return nil, fmt.Errorf("sync branch root after publication: %w", err)
	}

	return Open(root, name)
}

func Open(root string, name string) (*Branch, error) {
	if !validName.MatchString(name) {
		return nil, fmt.Errorf("invalid branch name %q", name)
	}

	directory := filepath.Join(root, name)

	var metadata Metadata
	if err := readJSON(filepath.Join(directory, "metadata.json"), &metadata); err != nil {
		return nil, err
	}

	if metadata.Version != 1 || metadata.Name != name {
		return nil, fmt.Errorf("invalid metadata for branch %q", name)
	}

	var baseState engine.State
	if err := readJSON(filepath.Join(directory, "base-state.json"), &baseState); err != nil {
		return nil, err
	}

	if baseState == nil {
		baseState = engine.State{}
	}

	log, err := store.OpenLog(filepath.Join(directory, "events.jsonl"))
	if err != nil {
		return nil, err
	}

	return &Branch{
		root:      root,
		metadata:  metadata,
		baseState: baseState,
		log:       log,
	}, nil
}

func (b *Branch) Metadata() Metadata {
	return b.metadata
}

// Events returns the most recently loaded event history.
// Use ReadEvents when changes from other handles or processes may exist.
func (b *Branch) Events() []engine.Event {
	return b.log.Events()
}

// ReadEvents refreshes the event history from durable storage.
func (b *Branch) ReadEvents() ([]engine.Event, error) {
	var events []engine.Event
	err := withLifecycleLock(b.root, b.metadata.Name, func() error {
		var err error
		events, err = b.log.ReadEvents()
		return err
	})
	return events, err
}

// HistoryHash returns the current ordered event-history hash.
func (b *Branch) HistoryHash() (string, error) {
	events, err := b.ReadEvents()
	if err != nil {
		return "", err
	}

	return engine.HistoryHash(events)
}

// VerifyHistory verifies the persisted history hash sidecar.
func (b *Branch) VerifyHistory() error {
	return withLifecycleLock(b.root, b.metadata.Name, func() error {
		return b.log.VerifyHistory()
	})
}

func (b *Branch) State() (engine.State, error) {
	events, err := b.ReadEvents()
	if err != nil {
		return nil, err
	}

	return engine.Replay(b.baseState, events)
}

// Snapshot returns the branch state and event count from the same event-log read.
func (b *Branch) Snapshot() (engine.State, uint64, error) {
	events, err := b.ReadEvents()
	if err != nil {
		return nil, 0, err
	}

	state, err := engine.Replay(b.baseState, events)
	if err != nil {
		return nil, 0, err
	}

	return state, uint64(len(events)), nil
}

// SnapshotAt reconstructs the branch state immediately after a local event
// sequence. Sequence zero represents the branch's initial base state.
func (b *Branch) SnapshotAt(sequence uint64) (engine.State, error) {
	events, err := b.ReadEvents()
	if err != nil {
		return nil, err
	}

	if sequence > uint64(len(events)) {
		return nil, fmt.Errorf(
			"requested sequence %d exceeds branch event count %d",
			sequence,
			len(events),
		)
	}

	return engine.Replay(b.baseState, events[:int(sequence)])
}

// Append validates and persists an event as one serialized transaction.
func (b *Branch) Append(event engine.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	return withLifecycleLock(b.root, b.metadata.Name, func() error {
		metadata, err := readMetadata(b.root, b.metadata.Name)
		if err != nil {
			return err
		}
		if metadata.Archived {
			return fmt.Errorf("branch %q is archived", b.metadata.Name)
		}

		_, err = b.log.AppendPrepared(func(
			events []engine.Event,
			next uint64,
		) (engine.Event, error) {
			if event.Sequence != 0 && event.Sequence != next {
				return engine.Event{}, fmt.Errorf(
					"expected local sequence %d, got %d",
					next,
					event.Sequence,
				)
			}

			candidate := event
			candidate.Sequence = next

			current, err := engine.Replay(b.baseState, events)
			if err != nil {
				return engine.Event{}, fmt.Errorf("replay branch state: %w", err)
			}

			if _, err := engine.Apply(current, candidate); err != nil {
				return engine.Event{}, fmt.Errorf("validate event: %w", err)
			}

			return candidate, nil
		})
		return err
	})
}

func (b *Branch) Close() error {
	return b.log.Close()
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open directory %s: %w", path, err)
	}

	syncErr := dir.Sync()
	closeErr := dir.Close()

	if syncErr != nil {
		syncErr = fmt.Errorf("sync directory: %w", syncErr)
	}
	if closeErr != nil {
		closeErr = fmt.Errorf("close directory: %w", closeErr)
	}

	if err := errors.Join(syncErr, closeErr); err != nil {
		return fmt.Errorf("directory %s: %w", path, err)
	}

	return nil
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}

	payload := append(data, '\n')
	n, writeErr := file.Write(payload)
	if writeErr == nil && n != len(payload) {
		writeErr = io.ErrShortWrite
	}
	if writeErr != nil {
		closeErr := file.Close()
		return fmt.Errorf("write %s: %w",
			filepath.Base(path), errors.Join(writeErr, closeErr))
	}

	if syncErr := file.Sync(); syncErr != nil {
		closeErr := file.Close()
		return fmt.Errorf("sync %s: %w",
			filepath.Base(path), errors.Join(syncErr, closeErr))
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}

	return nil
}

func rewriteJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("open %s: %w", filepath.Base(path), err)
	}
	payload := append(data, '\n')
	n, writeErr := file.Write(payload)
	if writeErr == nil && n != len(payload) {
		writeErr = io.ErrShortWrite
	}
	if writeErr != nil {
		closeErr := file.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), errors.Join(writeErr, closeErr))
	}
	if syncErr := file.Sync(); syncErr != nil {
		closeErr := file.Close()
		return fmt.Errorf("sync %s: %w", filepath.Base(path), errors.Join(syncErr, closeErr))
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	return nil
}

func readJSON(path string, destination any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}

	if err := json.Unmarshal(data, destination); err != nil {
		return fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}

	return nil
}
