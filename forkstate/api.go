// Package forkstate provides the supported Go API for deterministic,
// branchable state-machine execution.
package forkstate

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Movineo/forkstate/internal/branch"
	"github.com/Movineo/forkstate/internal/engine"
	snapshotstore "github.com/Movineo/forkstate/internal/snapshot"
)

// State is the integer-valued reference state used by FORKSTATE.
type State map[string]int64

// Event is one deterministic state transition.
type Event struct {
	Sequence uint64
	Type     string
	Key      string
	Value    int64
}

// StateMachine applies application-defined events to application-defined
// state. Apply must not mutate state that the caller may reuse.
type StateMachine[S any, E any] interface {
	InitialState() S
	Apply(state S, event E) (S, error)
}

// Replay deterministically applies application-defined events in order.
//
// The machine owns state cloning and event semantics. This helper provides a
// typed replay contract without coupling application state to the reference
// integer-map storage format.
func Replay[S any, E any](machine StateMachine[S, E], events []E) (S, error) {
	if machine == nil {
		var zero S
		return zero, fmt.Errorf("state machine cannot be nil")
	}

	state := machine.InitialState()
	for index, event := range events {
		next, err := machine.Apply(state, event)
		if err != nil {
			var zero S
			return zero, fmt.Errorf("event %d failed: %w", index+1, err)
		}
		state = next
	}
	return state, nil
}

// Metadata describes branch lineage.
type Metadata struct {
	Version      int
	Name         string
	Parent       string
	ForkSequence uint64
}

// Change describes one state difference.
type Change struct {
	Key          string
	Kind         string
	Before       int64
	After        int64
	BeforeExists bool
	AfterExists  bool
}

// Comparison contains the state comparison between two branches.
type Comparison struct {
	FirstBranch  string
	SecondBranch string
	FirstHash    string
	SecondHash   string
	Equal        bool
	Changes      []Change
}

// Snapshot is a durable, validated branch checkpoint.
type Snapshot struct {
	Version            int
	Project            string
	Branch             string
	Sequence           uint64
	StateSchemaVersion int
	StateHash          string
	HistoryHash        string
	State              State
}

// Project is a handle to a FORKSTATE project directory.
type Project struct {
	root string
}

// Branch is a handle to one project branch.
type Branch struct {
	project *Project
	inner   *branch.Branch
}

// CreateProject creates a project with an empty main branch.
func CreateProject(root string) (*Project, error) {
	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, fmt.Errorf("create project: %w", err)
	}

	project := &Project{root: root}
	main, err := branch.Create(project.branchRoot(), "main", "", 0, engine.State{})
	if err != nil {
		return nil, fmt.Errorf("create main branch: %w", err)
	}
	if err := main.Close(); err != nil {
		return nil, fmt.Errorf("close main branch: %w", err)
	}

	return project, nil
}

// OpenProject opens an existing project directory.
func OpenProject(root string) (*Project, error) {
	project := &Project{root: root}
	if _, err := os.Stat(filepath.Join(project.branchRoot(), "main")); err != nil {
		return nil, fmt.Errorf("open project: %w", err)
	}
	return project, nil
}

// Root returns the project directory.
func (p *Project) Root() string {
	if p == nil {
		return ""
	}
	return p.root
}

// OpenBranch opens a branch and takes ownership of its handle.
func (p *Project) OpenBranch(name string) (*Branch, error) {
	if p == nil {
		return nil, fmt.Errorf("project cannot be nil")
	}
	opened, err := branch.Open(p.branchRoot(), name)
	if err != nil {
		return nil, fmt.Errorf("open branch %q: %w", name, err)
	}
	return &Branch{project: p, inner: opened}, nil
}

// Fork creates a branch from the source branch head.
func (p *Project) Fork(sourceName string, newName string) (*Branch, error) {
	return p.ForkAt(sourceName, newName, nil)
}

// ForkAt creates a branch from a selected source history sequence.
func (p *Project) ForkAt(sourceName string, newName string, sequence *uint64) (*Branch, error) {
	source, err := p.OpenBranch(sourceName)
	if err != nil {
		return nil, err
	}
	defer source.Close()

	var state State
	var forkSequence uint64
	if sequence == nil {
		state, forkSequence, err = source.Snapshot()
	} else {
		forkSequence = *sequence
		state, err = source.SnapshotAt(forkSequence)
	}
	if err != nil {
		return nil, fmt.Errorf("snapshot source branch: %w", err)
	}

	created, err := branch.Create(
		p.branchRoot(),
		newName,
		sourceName,
		forkSequence,
		toEngineState(state),
	)
	if err != nil {
		return nil, fmt.Errorf("create branch: %w", err)
	}
	return &Branch{project: p, inner: created}, nil
}

// Promote atomically applies an eligible child branch to its parent.
func (p *Project) Promote(parentName string, childName string) error {
	parent, err := p.OpenBranch(parentName)
	if err != nil {
		return err
	}
	defer parent.Close()

	child, err := p.OpenBranch(childName)
	if err != nil {
		return err
	}
	defer child.Close()

	if err := branch.Promote(parent.inner, child.inner); err != nil {
		return fmt.Errorf("promote branch %q into %q: %w", childName, parentName, err)
	}
	return nil
}

// Archive marks a branch read-only while preserving its history.
func (p *Project) Archive(name string) error {
	if p == nil {
		return fmt.Errorf("project cannot be nil")
	}
	return branch.Archive(p.branchRoot(), name)
}

// Delete removes a non-main leaf branch.
func (p *Project) Delete(name string) error {
	if p == nil {
		return fmt.Errorf("project cannot be nil")
	}
	return branch.Delete(p.branchRoot(), name)
}

// Export writes a self-contained branch archive.
func (b *Branch) Export(path string) error {
	if b == nil || b.inner == nil {
		return fmt.Errorf("branch is nil")
	}
	return branch.Export(b.project.branchRoot(), b.inner.Metadata().Name, path)
}

// Import creates a branch from an archive. An empty name preserves the
// archived branch name.
func (p *Project) Import(path, name string) (*Branch, error) {
	if p == nil {
		return nil, fmt.Errorf("project cannot be nil")
	}
	created, err := branch.Import(p.branchRoot(), path, name)
	if err != nil {
		return nil, err
	}
	return &Branch{project: p, inner: created}, nil
}

func (p *Project) branchRoot() string {
	return filepath.Join(p.root, ".forkstate", "branches")
}

// Metadata returns branch lineage metadata.
func (b *Branch) Metadata() Metadata {
	if b == nil || b.inner == nil {
		return Metadata{}
	}
	return fromMetadata(b.inner.Metadata())
}

// Append validates and durably appends an event.
func (b *Branch) Append(event Event) error {
	if b == nil || b.inner == nil {
		return fmt.Errorf("branch is nil")
	}
	return b.inner.Append(toEngineEvent(event))
}

// Events returns a copy of the current event history.
func (b *Branch) Events() ([]Event, error) {
	if b == nil || b.inner == nil {
		return nil, fmt.Errorf("branch is nil")
	}
	events, err := b.inner.ReadEvents()
	if err != nil {
		return nil, err
	}
	return fromEngineEvents(events), nil
}

// State reconstructs the current branch state.
func (b *Branch) State() (State, error) {
	if b == nil || b.inner == nil {
		return nil, fmt.Errorf("branch is nil")
	}
	state, err := b.inner.State()
	if err != nil {
		return nil, err
	}
	return fromEngineState(state), nil
}

// Snapshot reconstructs state and returns its local event sequence.
func (b *Branch) Snapshot() (State, uint64, error) {
	if b == nil || b.inner == nil {
		return nil, 0, fmt.Errorf("branch is nil")
	}
	state, sequence, err := b.inner.Snapshot()
	if err != nil {
		return nil, 0, err
	}
	return fromEngineState(state), sequence, nil
}

// SnapshotAt reconstructs state immediately after a local event sequence.
func (b *Branch) SnapshotAt(sequence uint64) (State, error) {
	if b == nil || b.inner == nil {
		return nil, fmt.Errorf("branch is nil")
	}
	state, err := b.inner.SnapshotAt(sequence)
	if err != nil {
		return nil, err
	}
	return fromEngineState(state), nil
}

// HistoryHash returns the current ordered event-history hash.
func (b *Branch) HistoryHash() (string, error) {
	if b == nil || b.inner == nil {
		return "", fmt.Errorf("branch is nil")
	}
	return b.inner.HistoryHash()
}

// VerifyHistory verifies the persisted ordered-history hash.
func (b *Branch) VerifyHistory() error {
	if b == nil || b.inner == nil {
		return fmt.Errorf("branch is nil")
	}
	return b.inner.VerifyHistory()
}

// CreateSnapshot durably writes a validated checkpoint at sequence.
func (b *Branch) CreateSnapshot(sequence uint64) (Snapshot, error) {
	if b == nil || b.inner == nil {
		return Snapshot{}, fmt.Errorf("branch is nil")
	}

	baseState, err := b.inner.SnapshotAt(0)
	if err != nil {
		return Snapshot{}, fmt.Errorf("read branch base state: %w", err)
	}
	events, err := b.inner.ReadEvents()
	if err != nil {
		return Snapshot{}, err
	}

	metadata := b.inner.Metadata()
	path := snapshotstore.Path(b.snapshotDirectory(), sequence)
	created, err := snapshotstore.Create(
		path,
		b.project.Root(),
		metadata.Name,
		sequence,
		baseState,
		events,
	)
	if err != nil {
		return Snapshot{}, err
	}
	return fromSnapshot(created), nil
}

// ListSnapshots loads all snapshots for this branch in sequence order.
func (b *Branch) ListSnapshots() ([]Snapshot, error) {
	if b == nil || b.inner == nil {
		return nil, fmt.Errorf("branch is nil")
	}
	snapshots, err := snapshotstore.List(b.snapshotDirectory())
	if err != nil {
		return nil, err
	}
	result := make([]Snapshot, len(snapshots))
	for index, snapshot := range snapshots {
		result[index] = fromSnapshot(snapshot)
	}
	return result, nil
}

// VerifySnapshot validates a checkpoint against the current branch history.
func (b *Branch) VerifySnapshot(snapshot Snapshot) error {
	if b == nil || b.inner == nil {
		return fmt.Errorf("branch is nil")
	}
	baseState, err := b.inner.SnapshotAt(0)
	if err != nil {
		return fmt.Errorf("read branch base state: %w", err)
	}
	events, err := b.inner.ReadEvents()
	if err != nil {
		return err
	}
	metadata := b.inner.Metadata()
	return snapshotstore.Validate(
		toSnapshot(snapshot),
		b.project.Root(),
		metadata.Name,
		baseState,
		events,
	)
}

// ReconstructFromSnapshot validates a checkpoint and replays its suffix.
// The boolean reports whether the snapshot was used or full replay was needed.
func (b *Branch) ReconstructFromSnapshot(snapshot Snapshot) (State, bool, error) {
	if b == nil || b.inner == nil {
		return nil, false, fmt.Errorf("branch is nil")
	}
	baseState, err := b.inner.SnapshotAt(0)
	if err != nil {
		return nil, false, fmt.Errorf("read branch base state: %w", err)
	}
	events, err := b.inner.ReadEvents()
	if err != nil {
		return nil, false, err
	}
	metadata := b.inner.Metadata()
	state, used, err := snapshotstore.ReconstructOrReplay(
		toSnapshot(snapshot),
		b.project.Root(),
		metadata.Name,
		baseState,
		events,
	)
	if err != nil {
		return nil, false, err
	}
	return fromEngineState(state), used, nil
}

// Compare compares this branch with another branch.
func (b *Branch) Compare(other *Branch) (Comparison, error) {
	if b == nil || b.inner == nil || other == nil || other.inner == nil {
		return Comparison{}, fmt.Errorf("branches cannot be nil")
	}
	result, err := branch.Compare(b.inner, other.inner)
	if err != nil {
		return Comparison{}, err
	}
	return fromComparison(result), nil
}

// Close releases the branch's filesystem resources.
func (b *Branch) Close() error {
	if b == nil || b.inner == nil {
		return nil
	}
	err := b.inner.Close()
	b.inner = nil
	return err
}

func (b *Branch) snapshotDirectory() string {
	return filepath.Join(
		b.project.Root(),
		".forkstate",
		"branches",
		b.inner.Metadata().Name,
		"snapshots",
	)
}

func toEngineState(state State) engine.State {
	result := make(engine.State, len(state))
	for key, value := range state {
		result[key] = value
	}
	return result
}

func fromEngineState(state engine.State) State {
	result := make(State, len(state))
	for key, value := range state {
		result[key] = value
	}
	return result
}

func toEngineEvent(event Event) engine.Event {
	return engine.Event{
		Sequence: event.Sequence,
		Type:     event.Type,
		Key:      event.Key,
		Value:    event.Value,
	}
}

func fromEngineEvents(events []engine.Event) []Event {
	result := make([]Event, len(events))
	for index, event := range events {
		result[index] = Event{
			Sequence: event.Sequence,
			Type:     event.Type,
			Key:      event.Key,
			Value:    event.Value,
		}
	}
	return result
}

func fromMetadata(metadata branch.Metadata) Metadata {
	return Metadata{
		Version:      metadata.Version,
		Name:         metadata.Name,
		Parent:       metadata.Parent,
		ForkSequence: metadata.ForkSequence,
	}
}

func fromComparison(comparison branch.Comparison) Comparison {
	changes := make([]Change, len(comparison.Changes))
	for index, change := range comparison.Changes {
		changes[index] = Change{
			Key:          change.Key,
			Kind:         change.Kind,
			Before:       change.Before,
			After:        change.After,
			BeforeExists: change.BeforeExists,
			AfterExists:  change.AfterExists,
		}
	}

	return Comparison{
		FirstBranch:  comparison.FirstBranch,
		SecondBranch: comparison.SecondBranch,
		FirstHash:    comparison.FirstHash,
		SecondHash:   comparison.SecondHash,
		Equal:        comparison.Equal,
		Changes:      changes,
	}
}

func fromSnapshot(snapshot snapshotstore.Snapshot) Snapshot {
	return Snapshot{
		Version:            snapshot.Version,
		Project:            snapshot.Project,
		Branch:             snapshot.Branch,
		Sequence:           snapshot.Sequence,
		StateSchemaVersion: snapshot.StateSchemaVersion,
		StateHash:          snapshot.StateHash,
		HistoryHash:        snapshot.HistoryHash,
		State:              fromEngineState(snapshot.State),
	}
}

func toSnapshot(snapshot Snapshot) snapshotstore.Snapshot {
	return snapshotstore.Snapshot{
		Version:            snapshot.Version,
		Project:            snapshot.Project,
		Branch:             snapshot.Branch,
		Sequence:           snapshot.Sequence,
		StateSchemaVersion: snapshot.StateSchemaVersion,
		StateHash:          snapshot.StateHash,
		HistoryHash:        snapshot.HistoryHash,
		State:              toEngineState(snapshot.State),
	}
}
