package main

import (
	"path/filepath"
	"testing"

	"github.com/Movineo/forkstate/internal/branch"
	"github.com/Movineo/forkstate/internal/engine"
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

func TestHistoricalForkUsesSelectedSequenceAndIsolatesFromParent(t *testing.T) {
	project := t.TempDir()

	commands := [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "balance", "100"},
		{"event", "append", project, "main", "add", "balance", "50"},
		{"event", "append", project, "main", "add", "balance", "25"},
		{"branch", "fork", project, "main", "historical", "--at", "1"},
		{"event", "append", project, "main", "add", "balance", "100"},
		{"event", "append", project, "historical", "add", "balance", "10"},
	}

	for _, args := range commands {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	tests := []struct {
		name         string
		expected     int64
		forkSequence uint64
		localEvents  uint64
	}{
		{"main", 275, 0, 4},
		{"historical", 110, 1, 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := branch.Open(branchRoot(project), tt.name)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()

			state, sequence, err := b.Snapshot()
			if err != nil {
				t.Fatal(err)
			}

			if state["balance"] != tt.expected {
				t.Errorf("balance: expected %d, got %d", tt.expected, state["balance"])
			}

			if sequence != tt.localEvents {
				t.Errorf("local events: expected %d, got %d", tt.localEvents, sequence)
			}

			if b.Metadata().ForkSequence != tt.forkSequence {
				t.Errorf(
					"fork sequence: expected %d, got %d",
					tt.forkSequence,
					b.Metadata().ForkSequence,
				)
			}
		})
	}

	historical, err := branch.Open(branchRoot(project), "historical")
	if err != nil {
		t.Fatal(err)
	}
	defer historical.Close()

	if historical.Metadata().Parent != "main" {
		t.Fatalf("expected parent main, got %q", historical.Metadata().Parent)
	}
}

func TestHistoricalForkRejectsSequenceBeyondHead(t *testing.T) {
	project := t.TempDir()

	commands := [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "balance", "100"},
	}

	for _, args := range commands {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	err := run([]string{
		"branch", "fork", project, "main", "invalid-fork", "--at", "2",
	})
	if err == nil {
		t.Fatal("expected historical fork beyond head to fail")
	}

	if _, err := branch.Open(branchRoot(project), "invalid-fork"); err == nil {
		t.Fatal("invalid historical fork unexpectedly created a branch")
	}
}

func TestHistoricalForkRejectsInvalidSequence(t *testing.T) {
	project := t.TempDir()

	if err := run([]string{"init", project}); err != nil {
		t.Fatal(err)
	}

	err := run([]string{
		"branch", "fork", project, "main", "invalid-fork", "--at", "abc",
	})
	if err == nil {
		t.Fatal("expected invalid sequence to fail")
	}
}

func TestBranchPromoteCommand(t *testing.T) {
	project := t.TempDir()

	commands := [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "balance", "1000"},
		{"branch", "fork", project, "main", "experiment"},
		{"event", "append", project, "experiment", "add", "balance", "250"},
		{"branch", "promote", project, "main", "experiment"},
	}

	for _, args := range commands {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	parent, err := branch.Open(branchRoot(project), "main")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	parentState, parentSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if parentState["balance"] != 1250 {
		t.Fatalf("parent balance = %d, want 1250", parentState["balance"])
	}
	if parentSequence != 2 {
		t.Fatalf("parent event count = %d, want 2", parentSequence)
	}

	child, err := branch.Open(branchRoot(project), "experiment")
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()

	childState, childSequence, err := child.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if childState["balance"] != 1250 || childSequence != 1 {
		t.Fatalf("child changed after promotion: state=%v sequence=%d",
			childState, childSequence)
	}
}

func TestBranchPromoteCommandRejectsStaleParent(t *testing.T) {
	project := t.TempDir()

	commands := [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "balance", "100"},
		{"branch", "fork", project, "main", "experiment"},
		{"event", "append", project, "main", "add", "balance", "10"},
		{"event", "append", project, "experiment", "add", "balance", "20"},
	}

	for _, args := range commands {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	err := run([]string{
		"branch", "promote", project, "main", "experiment",
	})
	if err == nil {
		t.Fatal("expected stale parent promotion to fail")
	}

	parent, err := branch.Open(branchRoot(project), "main")
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	state, sequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if state["balance"] != 110 || sequence != 2 {
		t.Fatalf("parent changed after rejected promotion: state=%v sequence=%d",
			state, sequence)
	}
}

func TestBranchPromoteCommandRejectsInvalidArguments(t *testing.T) {
	project := t.TempDir()

	if err := run([]string{"init", project}); err != nil {
		t.Fatal(err)
	}

	err := run([]string{"branch", "promote", project, "main"})
	if err == nil {
		t.Fatal("expected invalid promotion arguments to fail")
	}
}

func TestHistoryHashAndVerifyCommands(t *testing.T) {
	project := t.TempDir()
	if err := run([]string{"init", project}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{
		"event", "append", project, "main", "set", "balance", "100",
	}); err != nil {
		t.Fatal(err)
	}

	b, err := branch.Open(branchRoot(project), "main")
	if err != nil {
		t.Fatal(err)
	}
	events, err := b.ReadEvents()
	if closeErr := b.Close(); err != nil || closeErr != nil {
		t.Fatalf("read/close branch: read=%v close=%v", err, closeErr)
	}
	expected, err := engine.HistoryHash(events)
	if err != nil {
		t.Fatal(err)
	}

	if err := run([]string{"history", "hash", project, "main"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"history", "verify", project, "main"}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"history", "verify", project, "main", expected}); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"history", "verify", project, "main", "invalid"}); err == nil {
		t.Fatal("expected invalid history hash to fail")
	}
}

func TestBranchArchiveAndDeleteCommands(t *testing.T) {
	project := t.TempDir()
	for _, args := range [][]string{
		{"init", project},
		{"branch", "fork", project, "main", "temporary"},
		{"branch", "archive", project, "temporary"},
	} {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	archived, err := branch.Open(branchRoot(project), "temporary")
	if err != nil {
		t.Fatal(err)
	}
	if !archived.Metadata().Archived {
		t.Fatal("expected branch to be archived")
	}
	archived.Close()

	if err := run([]string{"branch", "delete", project, "temporary"}); err != nil {
		t.Fatal(err)
	}
	if _, err := branch.Open(branchRoot(project), "temporary"); err == nil {
		t.Fatal("deleted branch still opens")
	}
}

func TestBranchExportAndImportCommands(t *testing.T) {
	project := t.TempDir()
	archive := filepath.Join(t.TempDir(), "branch.json")
	for _, args := range [][]string{
		{"init", project},
		{"event", "append", project, "main", "set", "value", "7"},
		{"branch", "export", project, "main", archive},
		{"branch", "import", project, archive, "restored"},
	} {
		if err := run(args); err != nil {
			t.Fatalf("run(%v): %v", args, err)
		}
	}

	restored, err := branch.Open(branchRoot(project), "restored")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	state, err := restored.State()
	if err != nil {
		t.Fatal(err)
	}
	if state["value"] != 7 {
		t.Fatalf("restored value = %d, want 7", state["value"])
	}
}
