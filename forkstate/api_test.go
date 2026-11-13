package forkstate_test

import (
	"reflect"
	"testing"

	"github.com/Movineo/forkstate"
)

type walletMachine struct{}

type walletEvent struct {
	Amount int64
}

func (walletMachine) InitialState() int64 {
	return 0
}

func (walletMachine) Apply(state int64, event walletEvent) (int64, error) {
	return state + event.Amount, nil
}

func TestGenericReplay(t *testing.T) {
	state, err := forkstate.Replay(walletMachine{}, []walletEvent{
		{Amount: 100},
		{Amount: -25},
	})
	if err != nil {
		t.Fatal(err)
	}
	if state != 75 {
		t.Fatalf("replayed state = %d, want 75", state)
	}
}

func TestPublicAPIProjectBranchLifecycle(t *testing.T) {
	project, err := forkstate.CreateProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	main, err := project.OpenBranch("main")
	if err != nil {
		t.Fatal(err)
	}
	if err := main.Append(forkstate.Event{Type: "set", Key: "balance", Value: 100}); err != nil {
		t.Fatal(err)
	}
	if err := main.Append(forkstate.Event{Type: "add", Key: "balance", Value: 50}); err != nil {
		t.Fatal(err)
	}

	branch, err := project.Fork("main", "experiment")
	if err != nil {
		t.Fatal(err)
	}
	if err := branch.Append(forkstate.Event{Type: "subtract", Key: "balance", Value: 20}); err != nil {
		t.Fatal(err)
	}

	state, err := branch.State()
	if err != nil {
		t.Fatal(err)
	}
	if state["balance"] != 130 {
		t.Fatalf("branch balance = %d, want 130", state["balance"])
	}

	comparison, err := main.Compare(branch)
	if err != nil {
		t.Fatal(err)
	}
	if comparison.Equal || len(comparison.Changes) != 1 {
		t.Fatalf("unexpected comparison: %#v", comparison)
	}

	historyHash, err := branch.HistoryHash()
	if err != nil {
		t.Fatal(err)
	}
	if len(historyHash) != 64 {
		t.Fatalf("history hash length = %d, want 64", len(historyHash))
	}
	if err := branch.VerifyHistory(); err != nil {
		t.Fatalf("verify persisted history: %v", err)
	}

	events, err := branch.Events()
	if err != nil {
		t.Fatal(err)
	}
	events[0].Value = 999
	unchanged, err := branch.State()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(unchanged, state) {
		t.Fatal("mutating returned events changed branch state")
	}

	if err := branch.Close(); err != nil {
		t.Fatal(err)
	}
	if err := main.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPublicAPIPromote(t *testing.T) {
	project, err := forkstate.CreateProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	main, err := project.OpenBranch("main")
	if err != nil {
		t.Fatal(err)
	}
	if err := main.Append(forkstate.Event{Type: "set", Key: "value", Value: 1}); err != nil {
		t.Fatal(err)
	}
	if err := main.Close(); err != nil {
		t.Fatal(err)
	}

	child, err := project.Fork("main", "child")
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Append(forkstate.Event{Type: "add", Key: "value", Value: 2}); err != nil {
		t.Fatal(err)
	}
	if err := child.Close(); err != nil {
		t.Fatal(err)
	}

	if err := project.Promote("main", "child"); err != nil {
		t.Fatal(err)
	}

	promoted, err := project.OpenBranch("main")
	if err != nil {
		t.Fatal(err)
	}
	defer promoted.Close()
	state, err := promoted.State()
	if err != nil {
		t.Fatal(err)
	}
	if state["value"] != 3 {
		t.Fatalf("promoted value = %d, want 3", state["value"])
	}
}

func TestPublicAPISnapshots(t *testing.T) {
	project, err := forkstate.CreateProject(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main, err := project.OpenBranch("main")
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()

	for _, event := range []forkstate.Event{
		{Type: "set", Key: "value", Value: 1},
		{Type: "add", Key: "value", Value: 2},
	} {
		if err := main.Append(event); err != nil {
			t.Fatal(err)
		}
	}

	snapshot, err := main.CreateSnapshot(1)
	if err != nil {
		t.Fatal(err)
	}
	if err := main.VerifySnapshot(snapshot); err != nil {
		t.Fatal(err)
	}

	state, used, err := main.ReconstructFromSnapshot(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if !used || state["value"] != 3 {
		t.Fatalf("snapshot reconstruction = %v, used=%v", state, used)
	}

	snapshots, err := main.ListSnapshots()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshots) != 1 || snapshots[0].Sequence != 1 {
		t.Fatalf("snapshots = %#v", snapshots)
	}
}
