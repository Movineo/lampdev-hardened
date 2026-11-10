package branch

import (
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func TestCompareBranches(t *testing.T) {
	root := t.TempDir()

	main, err := Create(
		root,
		"main",
		"",
		0,
		engine.State{"balance": 1000, "stock": 50},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer main.Close()

	experiment, err := Create(
		root,
		"experiment",
		"main",
		0,
		engine.State{"balance": 1000, "stock": 50},
	)
	if err != nil {
		t.Fatal(err)
	}
	defer experiment.Close()

	err = experiment.Append(engine.Event{
		Type:  "subtract",
		Key:   "balance",
		Value: 300,
	})
	if err != nil {
		t.Fatal(err)
	}

	result, err := Compare(main, experiment)
	if err != nil {
		t.Fatal(err)
	}

	if result.Equal {
		t.Fatal("expected branches to differ")
	}

	if len(result.Changes) != 1 {
		t.Fatalf("expected 1 change, got %d", len(result.Changes))
	}

	change := result.Changes[0]

	if change.Key != "balance" ||
		change.Kind != "changed" ||
		change.Before != 1000 ||
		change.After != 700 {
		t.Fatalf("unexpected change: %+v", change)
	}

	if result.FirstHash == result.SecondHash {
		t.Fatal("different states should have different hashes")
	}
}

func TestCompareIdenticalBranches(t *testing.T) {
	root := t.TempDir()

	first, err := Create(root, "first", "", 0, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := Create(root, "second", "", 0, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	result, err := Compare(first, second)
	if err != nil {
		t.Fatal(err)
	}

	if !result.Equal {
		t.Fatal("expected identical branches")
	}

	if result.FirstHash != result.SecondHash {
		t.Fatal("identical states should have identical hashes")
	}

	if len(result.Changes) != 0 {
		t.Fatalf("expected no changes, got %d", len(result.Changes))
	}
}

func TestCompareRejectsNilBranch(t *testing.T) {
	_, err := Compare(nil, nil)

	if err == nil {
		t.Fatal("expected error when comparing nil branches")
	}
}
