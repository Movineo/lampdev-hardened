package branch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/Movineo/forkstate/internal/engine"
	"github.com/Movineo/forkstate/internal/store"
)

var validName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

type Metadata struct {
	Version      int    `json:"version"`
	Name         string `json:"name"`
	Parent       string `json:"parent"`
	ForkSequence uint64 `json:"fork_sequence"`
}

type Branch struct {
	mu        sync.Mutex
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

	if _, err := os.Stat(destination); err == nil {
		return nil, fmt.Errorf("branch %q already exists", name)
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("check branch destination: %w", err)
	}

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
		return nil, err
	}

	if err := os.Rename(temporary, destination); err != nil {
		return nil, fmt.Errorf("publish branch: %w", err)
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
	return b.log.ReadEvents()
}

func (b *Branch) State() (engine.State, error) {
	events, err := b.ReadEvents()
	if err != nil {
		return nil, err
	}

	return engine.Replay(b.baseState, events)
}

// Append validates and persists an event as one serialized transaction.
func (b *Branch) Append(event engine.Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()

	_, err := b.log.AppendPrepared(func(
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
}

func (b *Branch) Close() error {
	return b.log.Close()
}

func writeJSON(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}

	if err := os.WriteFile(path, append(data, '\n'), 0644); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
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
