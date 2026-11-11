package main

import (
	"testing"

	"github.com/Movineo/forkstate/internal/branch"
)

func TestBranchForkCommandCreatesMultiGenerationLineage(t *testing.T) {
	project := t.TempDir()

	commands := [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "balance", "1000"},
		{"event", "append", project, "main", "set", "stock", "50"},
		{"branch", "fork", project, "main", "experiment-a"},
		{"event", "append", project, "experiment-a", "subtract", "balance", "300"},
		{"branch", "fork", project, "experiment-a", "experiment-a-2"},
		{"event", "append", project, "experiment-a-2", "add", "balance", "50"},
		{"branch", "create", project, "legacy-create"},
	}

	for _, args := range commands {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	tests := []struct {
		name         string
		parent       string
		forkSequence uint64
		balance      int64
		stock        int64
		localEvents  uint64
	}{
		{"main", "", 0, 1000, 50, 2},
		{"experiment-a", "main", 2, 700, 50, 1},
		{"experiment-a-2", "experiment-a", 1, 750, 50, 1},
		{"legacy-create", "main", 2, 1000, 50, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := branch.Open(branchRoot(project), tt.name)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()

			metadata := b.Metadata()

			if metadata.Parent != tt.parent {
				t.Errorf("parent: expected %q, got %q", tt.parent, metadata.Parent)
			}

			if metadata.ForkSequence != tt.forkSequence {
				t.Errorf(
					"fork sequence: expected %d, got %d",
					tt.forkSequence,
					metadata.ForkSequence,
				)
			}

			state, sequence, err := b.Snapshot()
			if err != nil {
				t.Fatal(err)
			}

			if sequence != tt.localEvents {
				t.Errorf("local event count: expected %d, got %d", tt.localEvents, sequence)
			}

			if state["balance"] != tt.balance {
				t.Errorf("balance: expected %d, got %d", tt.balance, state["balance"])
			}

			if state["stock"] != tt.stock {
				t.Errorf("stock: expected %d, got %d", tt.stock, state["stock"])
			}
		})
	}
}
