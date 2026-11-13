package snapshot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Movineo/forkstate/internal/engine"
)

const (
	formatVersion      = 1
	stateSchemaVersion = 1
	fileSuffix         = ".snapshot.json"
)

// Snapshot is a validated state checkpoint for one branch and event sequence.
type Snapshot struct {
	Version            int          `json:"version"`
	Project            string       `json:"project"`
	Branch             string       `json:"branch"`
	Sequence           uint64       `json:"sequence"`
	StateSchemaVersion int          `json:"state_schema_version"`
	StateHash          string       `json:"state_hash"`
	HistoryHash        string       `json:"history_hash"`
	State              engine.State `json:"state"`
}

// Path returns the conventional path for a sequence in a snapshot directory.
func Path(directory string, sequence uint64) string {
	return filepath.Join(directory, strconv.FormatUint(sequence, 10)+fileSuffix)
}

// Create validates and atomically writes a snapshot at path.
func Create(
	path string,
	project string,
	branch string,
	sequence uint64,
	baseState engine.State,
	events []engine.Event,
) (Snapshot, error) {
	if project == "" {
		return Snapshot{}, fmt.Errorf("snapshot project cannot be empty")
	}
	if branch == "" {
		return Snapshot{}, fmt.Errorf("snapshot branch cannot be empty")
	}
	if sequence > uint64(len(events)) {
		return Snapshot{}, fmt.Errorf(
			"snapshot sequence %d exceeds event count %d",
			sequence,
			len(events),
		)
	}

	state, err := engine.Replay(baseState, events[:int(sequence)])
	if err != nil {
		return Snapshot{}, fmt.Errorf("replay snapshot state: %w", err)
	}
	historyHash, err := engine.HistoryHash(events[:int(sequence)])
	if err != nil {
		return Snapshot{}, fmt.Errorf("hash snapshot history: %w", err)
	}

	snapshot := Snapshot{
		Version:            formatVersion,
		Project:            project,
		Branch:             branch,
		Sequence:           sequence,
		StateSchemaVersion: stateSchemaVersion,
		StateHash:          engine.Hash(state),
		HistoryHash:        historyHash,
		State:              state,
	}

	if err := writeAtomically(path, snapshot); err != nil {
		return Snapshot{}, err
	}

	return snapshot, nil
}

// Load reads and validates the snapshot's self-contained metadata and state.
// It does not trust the snapshot until Validate is called with the event log.
func Load(path string) (Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read snapshot: %w", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var snapshot Snapshot
	if err := decoder.Decode(&snapshot); err != nil {
		return Snapshot{}, fmt.Errorf("decode snapshot: %w", err)
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Snapshot{}, fmt.Errorf("snapshot contains multiple JSON values")
		}
		return Snapshot{}, fmt.Errorf("decode snapshot trailing data: %w", err)
	}

	if err := validateMetadata(snapshot); err != nil {
		return Snapshot{}, err
	}

	return snapshot, nil
}

// Validate checks snapshot identity, hashes, and state against a full history.
func Validate(
	snapshot Snapshot,
	project string,
	branch string,
	baseState engine.State,
	events []engine.Event,
) error {
	if err := validateMetadata(snapshot); err != nil {
		return err
	}
	if snapshot.Project != project {
		return fmt.Errorf(
			"snapshot project mismatch: expected %q, got %q",
			project,
			snapshot.Project,
		)
	}
	if snapshot.Branch != branch {
		return fmt.Errorf(
			"snapshot branch mismatch: expected %q, got %q",
			branch,
			snapshot.Branch,
		)
	}
	if snapshot.Sequence > uint64(len(events)) {
		return fmt.Errorf(
			"snapshot sequence %d exceeds event count %d",
			snapshot.Sequence,
			len(events),
		)
	}

	prefix := events[:int(snapshot.Sequence)]
	expectedHistoryHash, err := engine.HistoryHash(prefix)
	if err != nil {
		return fmt.Errorf("hash snapshot history: %w", err)
	}
	if snapshot.HistoryHash != expectedHistoryHash {
		return fmt.Errorf(
			"snapshot history hash mismatch: expected %s, got %s",
			expectedHistoryHash,
			snapshot.HistoryHash,
		)
	}

	expectedState, err := engine.Replay(baseState, prefix)
	if err != nil {
		return fmt.Errorf("replay snapshot history: %w", err)
	}
	if snapshot.StateHash != engine.Hash(snapshot.State) {
		return fmt.Errorf("snapshot state hash does not match snapshot state")
	}
	if snapshot.StateHash != engine.Hash(expectedState) {
		return fmt.Errorf("snapshot state does not match event history")
	}

	return nil
}

// Reconstruct validates a snapshot and replays events after its sequence.
func Reconstruct(
	snapshot Snapshot,
	project string,
	branch string,
	baseState engine.State,
	events []engine.Event,
) (engine.State, error) {
	if err := Validate(snapshot, project, branch, baseState, events); err != nil {
		return nil, fmt.Errorf("validate snapshot: %w", err)
	}

	state := snapshot.State.Clone()
	suffix := events[int(snapshot.Sequence):]
	for index, event := range suffix {
		if event.Sequence != snapshot.Sequence+uint64(index)+1 {
			return nil, fmt.Errorf(
				"invalid event sequence after snapshot: expected %d, got %d",
				snapshot.Sequence+uint64(index)+1,
				event.Sequence,
			)
		}

		next, err := engine.Apply(state, event)
		if err != nil {
			return nil, fmt.Errorf("apply event %d after snapshot: %w", event.Sequence, err)
		}
		state = next
	}

	return state, nil
}

// ReconstructOrReplay uses a validated snapshot when possible and otherwise
// safely falls back to full replay. The boolean reports whether the snapshot
// was used.
func ReconstructOrReplay(
	snapshot Snapshot,
	project string,
	branch string,
	baseState engine.State,
	events []engine.Event,
) (engine.State, bool, error) {
	state, err := Reconstruct(snapshot, project, branch, baseState, events)
	if err == nil {
		return state, true, nil
	}

	state, replayErr := engine.Replay(baseState, events)
	if replayErr != nil {
		return nil, false, fmt.Errorf(
			"snapshot invalid: %v; full replay failed: %w",
			err,
			replayErr,
		)
	}

	return state, false, nil
}

// List loads all snapshots in directory ordered by sequence.
func List(directory string) ([]Snapshot, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, fmt.Errorf("read snapshot directory: %w", err)
	}

	snapshots := make([]Snapshot, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), fileSuffix) {
			continue
		}

		snapshot, err := Load(filepath.Join(directory, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("load snapshot %q: %w", entry.Name(), err)
		}
		snapshots = append(snapshots, snapshot)
	}

	sort.Slice(snapshots, func(i, j int) bool {
		return snapshots[i].Sequence < snapshots[j].Sequence
	})

	return snapshots, nil
}

// Cleanup removes snapshots older than keepFrom and syncs the directory.
func Cleanup(directory string, keepFrom uint64) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("read snapshot directory: %w", err)
	}

	removed := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), fileSuffix) {
			continue
		}

		snapshot, err := Load(filepath.Join(directory, entry.Name()))
		if err != nil {
			return fmt.Errorf("load snapshot %q for cleanup: %w", entry.Name(), err)
		}
		if snapshot.Sequence >= keepFrom {
			continue
		}

		if err := os.Remove(filepath.Join(directory, entry.Name())); err != nil {
			return fmt.Errorf("remove snapshot %q: %w", entry.Name(), err)
		}
		removed = true
	}

	if !removed {
		return nil
	}
	if err := syncDirectory(directory); err != nil {
		return fmt.Errorf("sync snapshot directory after cleanup: %w", err)
	}
	return nil
}

func validateMetadata(snapshot Snapshot) error {
	if snapshot.Version != formatVersion {
		return fmt.Errorf("unsupported snapshot format version %d", snapshot.Version)
	}
	if snapshot.Project == "" {
		return fmt.Errorf("snapshot project cannot be empty")
	}
	if snapshot.Branch == "" {
		return fmt.Errorf("snapshot branch cannot be empty")
	}
	if snapshot.StateSchemaVersion != stateSchemaVersion {
		return fmt.Errorf(
			"unsupported snapshot state schema version %d",
			snapshot.StateSchemaVersion,
		)
	}
	if snapshot.State == nil {
		return fmt.Errorf("snapshot state cannot be null")
	}
	if len(snapshot.StateHash) != 64 || len(snapshot.HistoryHash) != 64 {
		return fmt.Errorf("snapshot hashes must be SHA-256 hex strings")
	}
	return nil
}

func writeAtomically(path string, snapshot Snapshot) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0755); err != nil {
		return fmt.Errorf("create snapshot directory: %w", err)
	}

	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return fmt.Errorf("encode snapshot: %w", err)
	}
	data = append(data, '\n')

	temporary, err := os.CreateTemp(directory, ".snapshot-*")
	if err != nil {
		return fmt.Errorf("create temporary snapshot: %w", err)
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
		return fmt.Errorf("set snapshot permissions: %w", err)
	}
	n, err := temporary.Write(data)
	if err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write snapshot: %w", err)
	}
	if n != len(data) {
		_ = temporary.Close()
		return fmt.Errorf("incomplete snapshot write: wrote %d of %d bytes", n, len(data))
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("sync snapshot: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close snapshot: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("publish snapshot: %w", err)
	}
	published = true

	if err := syncDirectory(directory); err != nil {
		return fmt.Errorf("sync snapshot directory: %w", err)
	}
	return nil
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	return errors.Join(syncErr, closeErr)
}
