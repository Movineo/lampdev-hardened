package snapshot

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func testHistory() (engine.State, []engine.Event) {
	return engine.State{"balance": 100}, []engine.Event{
		{Sequence: 1, Type: "add", Key: "balance", Value: 50},
		{Sequence: 2, Type: "subtract", Key: "balance", Value: 20},
		{Sequence: 3, Type: "set", Key: "status", Value: 1},
	}
}

func TestCreateLoadValidateAndReconstruct(t *testing.T) {
	baseState, events := testHistory()
	path := Path(filepath.Join(t.TempDir(), "snapshots"), 2)

	created, err := Create(path, "project", "main", 2, baseState, events)
	if err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, created) {
		t.Fatalf("loaded snapshot = %#v, want %#v", loaded, created)
	}

	if err := Validate(loaded, "project", "main", baseState, events); err != nil {
		t.Fatal(err)
	}

	state, err := Reconstruct(loaded, "project", "main", baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	full, err := engine.Replay(baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state, full) || engine.Hash(state) != engine.Hash(full) {
		t.Fatalf("snapshot reconstruction = %v, full replay = %v", state, full)
	}
}

func TestRejectsTamperedSnapshot(t *testing.T) {
	baseState, events := testHistory()
	path := Path(filepath.Join(t.TempDir(), "snapshots"), 2)

	snapshot, err := Create(path, "project", "main", 2, baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.State["balance"] = 999

	if err := Validate(snapshot, "project", "main", baseState, events); err == nil {
		t.Fatal("expected tampered state to fail validation")
	}

	state, used, err := ReconstructOrReplay(snapshot, "project", "main", baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	if used {
		t.Fatal("expected invalid snapshot to be bypassed")
	}
	full, err := engine.Replay(baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state, full) {
		t.Fatalf("fallback state = %v, full replay = %v", state, full)
	}
}

func TestRejectsTamperedHistory(t *testing.T) {
	baseState, events := testHistory()
	path := Path(filepath.Join(t.TempDir(), "snapshots"), 2)

	snapshot, err := Create(path, "project", "main", 2, baseState, events)
	if err != nil {
		t.Fatal(err)
	}
	events[1].Value = 21

	if err := Validate(snapshot, "project", "main", baseState, events); err == nil {
		t.Fatal("expected tampered history to fail validation")
	}
}

func TestListAndCleanup(t *testing.T) {
	baseState, events := testHistory()
	directory := filepath.Join(t.TempDir(), "snapshots")

	for _, sequence := range []uint64{3, 1, 2} {
		if _, err := Create(Path(directory, sequence), "project", "main", sequence, baseState, events); err != nil {
			t.Fatal(err)
		}
	}

	snapshots, err := List(directory)
	if err != nil {
		t.Fatal(err)
	}
	if got := []uint64{snapshots[0].Sequence, snapshots[1].Sequence, snapshots[2].Sequence}; !reflect.DeepEqual(got, []uint64{1, 2, 3}) {
		t.Fatalf("snapshot sequences = %v", got)
	}

	if err := Cleanup(directory, 3); err != nil {
		t.Fatal(err)
	}
	snapshots, err = List(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].Sequence != 3 {
		t.Fatalf("snapshots after cleanup = %#v", snapshots)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"extra":true}`), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown snapshot field to fail")
	}
}
