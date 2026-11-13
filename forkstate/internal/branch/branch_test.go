package branch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func TestBranchesHaveIndependentExecution(t *testing.T) {
	root := t.TempDir()
	initial := engine.State{"balance": 1000}

	a, err := Create(root, "experiment-a", "main", 5, initial)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	b, err := Create(root, "experiment-b", "main", 5, initial)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if err := a.Append(engine.Event{
		Type:  "add",
		Key:   "balance",
		Value: 500,
	}); err != nil {
		t.Fatal(err)
	}

	if err := b.Append(engine.Event{
		Type:  "subtract",
		Key:   "balance",
		Value: 300,
	}); err != nil {
		t.Fatal(err)
	}

	stateA, err := a.State()
	if err != nil {
		t.Fatal(err)
	}

	stateB, err := b.State()
	if err != nil {
		t.Fatal(err)
	}

	if stateA["balance"] != 1500 {
		t.Fatalf("branch A: expected 1500, got %d", stateA["balance"])
	}

	if stateB["balance"] != 700 {
		t.Fatalf("branch B: expected 700, got %d", stateB["balance"])
	}

	if initial["balance"] != 1000 {
		t.Fatal("original state was modified")
	}
}

func TestBranchSnapshotReturnsConsistentStateAndSequence(t *testing.T) {
	root := t.TempDir()

	b, err := Create(root, "snapshot-test", "main", 3, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	for _, event := range []engine.Event{
		{Type: "add", Key: "balance", Value: 200},
		{Type: "subtract", Key: "balance", Value: 50},
	} {
		if err := b.Append(event); err != nil {
			t.Fatal(err)
		}
	}

	snapshot, sequence, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if sequence != 2 {
		t.Fatalf("expected snapshot sequence 2, got %d", sequence)
	}

	if snapshot["balance"] != 1150 {
		t.Fatalf("expected snapshot balance 1150, got %d", snapshot["balance"])
	}

	if err := b.Append(engine.Event{
		Type:  "add",
		Key:   "balance",
		Value: 100,
	}); err != nil {
		t.Fatal(err)
	}

	if snapshot["balance"] != 1150 {
		t.Fatalf("snapshot changed after subsequent append: got %d", snapshot["balance"])
	}

	current, currentSequence, err := b.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if currentSequence != 3 {
		t.Fatalf("expected current sequence 3, got %d", currentSequence)
	}

	if current["balance"] != 1250 {
		t.Fatalf("expected current balance 1250, got %d", current["balance"])
	}
}

func TestBranchSurvivesReopening(t *testing.T) {
	root := t.TempDir()

	b, err := Create(root, "recovery-test", "main", 2, engine.State{
		"balance": 100,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.Append(engine.Event{
		Type:  "add",
		Key:   "balance",
		Value: 50,
	}); err != nil {
		t.Fatal(err)
	}

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(root, "recovery-test")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	state, err := reopened.State()
	if err != nil {
		t.Fatal(err)
	}

	if state["balance"] != 150 {
		t.Fatalf("expected 150 after reopening, got %d", state["balance"])
	}
}

func TestRejectsDuplicateBranch(t *testing.T) {
	root := t.TempDir()

	b, err := Create(root, "main", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	b.Close()

	_, err = Create(root, "main", "", 0, engine.State{})
	if err == nil {
		t.Fatal("expected duplicate branch error")
	}
}

func TestConcurrentBranchCreationRejectsDuplicates(t *testing.T) {
	const workers = 16

	root := t.TempDir()
	start := make(chan struct{})
	results := make(chan struct {
		index  int
		branch *Branch
		err    error
	}, workers)

	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func(index int) {
			defer wg.Done()
			<-start

			b, err := Create(
				root,
				"shared-branch",
				"",
				uint64(index),
				engine.State{"creator": int64(index)},
			)

			results <- struct {
				index  int
				branch *Branch
				err    error
			}{index, b, err}
		}(i)
	}

	close(start)
	wg.Wait()
	close(results)

	successes := 0
	var winnerIndex int
	var winner *Branch

	for result := range results {
		if result.err != nil {
			continue
		}

		successes++
		winnerIndex = result.index
		winner = result.branch
	}

	if successes != 1 {
		t.Fatalf("expected exactly one successful creator, got %d", successes)
	}
	defer winner.Close()

	reopened, err := Open(root, "shared-branch")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	metadata := reopened.Metadata()
	if metadata.ForkSequence != uint64(winnerIndex) {
		t.Fatalf(
			"branch was overwritten: expected fork sequence %d, got %d",
			winnerIndex,
			metadata.ForkSequence,
		)
	}

	state, err := reopened.State()
	if err != nil {
		t.Fatal(err)
	}

	if state["creator"] != int64(winnerIndex) {
		t.Fatalf(
			"branch state was overwritten: expected creator %d, got %d",
			winnerIndex,
			state["creator"],
		)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}

	visibleEntries := make([]os.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Name()[0] != '.' {
			visibleEntries = append(visibleEntries, entry)
		}
	}
	if len(visibleEntries) != 1 || visibleEntries[0].Name() != "shared-branch" {
		t.Fatalf("unexpected branch root contents: %v", entries)
	}
}

func TestRejectsInvalidBranchName(t *testing.T) {
	_, err := Create(t.TempDir(), "../outside", "main", 0, engine.State{})
	if err == nil {
		t.Fatal("expected invalid branch name error")
	}
}

func TestArchivePreventsAppend(t *testing.T) {
	root := t.TempDir()
	b, err := Create(root, "archivable", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if err := Archive(root, "archivable"); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, "archivable")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if !reopened.Metadata().Archived {
		t.Fatal("expected archived metadata after archive")
	}
	if err := b.Append(engine.Event{Type: "set", Key: "value", Value: 1}); err == nil {
		t.Fatal("expected archived branch append to fail")
	}
}

func TestDeleteRejectsChildrenAndDeletesLeaf(t *testing.T) {
	root := t.TempDir()
	parent, err := Create(root, "parent", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	parent.Close()
	child, err := Create(root, "child", "parent", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	child.Close()

	if err := Delete(root, "parent"); err == nil {
		t.Fatal("expected parent deletion with child to fail")
	}
	if err := Delete(root, "child"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "child")); !os.IsNotExist(err) {
		t.Fatalf("child branch still exists: %v", err)
	}
}

func TestConcurrentAppends(t *testing.T) {
	const workers = 32

	b, err := Create(t.TempDir(), "concurrent-test", "", 0, engine.State{
		"counter": 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if err := b.Append(engine.Event{
				Type:  "add",
				Key:   "counter",
				Value: 1,
			}); err != nil {
				errs <- err
			}
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("concurrent append failed: %v", err)
	}

	events := b.Events()
	if len(events) != workers {
		t.Fatalf("expected %d events, got %d", workers, len(events))
	}

	for i, event := range events {
		expected := uint64(i + 1)
		if event.Sequence != expected {
			t.Errorf("event %d: expected sequence %d, got %d",
				i, expected, event.Sequence)
		}
	}

	state, err := b.State()
	if err != nil {
		t.Fatal(err)
	}

	if state["counter"] != workers {
		t.Fatalf("expected counter %d, got %d", workers, state["counter"])
	}
}

func TestConcurrentAppendsAcrossHandles(t *testing.T) {
	root := t.TempDir()

	first, err := Create(root, "shared", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	second, err := Open(root, "shared")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	const count = 40

	errors := make(chan error, count)
	var wg sync.WaitGroup

	for i := 0; i < count; i++ {
		target := first
		if i%2 == 1 {
			target = second
		}

		wg.Add(1)
		go func(b *Branch) {
			defer wg.Done()
			errors <- b.Append(engine.Event{
				Type:  "add",
				Key:   "counter",
				Value: 1,
			})
		}(target)
	}

	wg.Wait()
	close(errors)

	for err := range errors {
		if err != nil {
			t.Errorf("concurrent append failed: %v", err)
		}
	}

	events, err := first.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}

	if len(events) != count {
		t.Fatalf("expected %d events, got %d", count, len(events))
	}

	for i, event := range events {
		expected := uint64(i + 1)
		if event.Sequence != expected {
			t.Fatalf(
				"event %d has sequence %d; expected %d",
				i,
				event.Sequence,
				expected,
			)
		}
	}

	state, err := second.State()
	if err != nil {
		t.Fatal(err)
	}

	if state["counter"] != count {
		t.Fatalf("expected counter %d, got %d", count, state["counter"])
	}
}

func TestConcurrentAppendsAcrossProcesses(t *testing.T) {
	root := t.TempDir()

	b, err := Create(root, "shared", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	const workersPerProcess = 30

	commands := make([]*exec.Cmd, 0, 2)

	for i := 0; i < 2; i++ {
		cmd := exec.Command(
			os.Args[0],
			"-test.run=^TestProcessAppendHelper$",
			"-test.count=1",
		)

		cmd.Env = append(os.Environ(),
			"FORKSTATE_TEST_APPEND_ROOT="+root,
			"FORKSTATE_TEST_APPEND_COUNT=30",
		)

		if err := cmd.Start(); err != nil {
			for _, started := range commands {
				_ = started.Process.Kill()
				_ = started.Wait()
			}
			t.Fatalf("start subprocess: %v", err)
		}

		commands = append(commands, cmd)
	}

	for i, cmd := range commands {
		if err := cmd.Wait(); err != nil {
			t.Errorf("subprocess %d failed: %v", i, err)
		}
	}

	reopened, err := Open(root, "shared")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	events, err := reopened.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}

	const expectedEvents = 2 * workersPerProcess

	if len(events) != expectedEvents {
		t.Fatalf("expected %d events, got %d", expectedEvents, len(events))
	}

	for i, event := range events {
		expected := uint64(i + 1)
		if event.Sequence != expected {
			t.Fatalf(
				"event %d has sequence %d; expected %d",
				i,
				event.Sequence,
				expected,
			)
		}
	}

	state, err := reopened.State()
	if err != nil {
		t.Fatal(err)
	}

	if state["counter"] != expectedEvents {
		t.Fatalf(
			"expected counter %d, got %d",
			expectedEvents,
			state["counter"],
		)
	}
}

// TestProcessAppendHelper is executed only by the subprocess test.
func TestProcessAppendHelper(t *testing.T) {
	root := os.Getenv("FORKSTATE_TEST_APPEND_ROOT")
	if root == "" {
		return
	}

	b, err := Open(root, "shared")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	const count = 30

	for i := 0; i < count; i++ {
		if err := b.Append(engine.Event{
			Type:  "add",
			Key:   "counter",
			Value: 1,
		}); err != nil {
			t.Fatalf("append event %d: %v", i+1, err)
		}
	}
}

func TestCreateCleansTemporaryDirectoryWhenSyncFails(t *testing.T) {
	root := t.TempDir()
	syncFailure := errors.New("injected directory sync failure")

	b, err := createWithDirectorySync(
		root,
		"sync-failure",
		"",
		0,
		engine.State{"balance": 100},
		func(string) error {
			return syncFailure
		},
	)

	if b != nil {
		_ = b.Close()
		t.Fatal("expected no branch when temporary directory sync fails")
	}
	if !errors.Is(err, syncFailure) {
		t.Fatalf("expected sync failure, got %v", err)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temporary directory cleanup, found: %v", entries)
	}
}

func TestCreateReportsRootSyncFailureAfterPublication(t *testing.T) {
	root := t.TempDir()
	syncFailure := errors.New("injected root directory sync failure")
	syncCalls := 0

	b, err := createWithDirectorySync(
		root,
		"published-branch",
		"",
		0,
		engine.State{"balance": 250},
		func(path string) error {
			syncCalls++
			if syncCalls == 2 {
				return syncFailure
			}
			return syncDirectory(path)
		},
	)

	if b != nil {
		_ = b.Close()
		t.Fatal("expected no branch after root sync failure")
	}
	if !errors.Is(err, syncFailure) {
		t.Fatalf("expected root sync failure, got %v", err)
	}
	if syncCalls != 2 {
		t.Fatalf("expected 2 directory sync calls, got %d", syncCalls)
	}

	branchPath := filepath.Join(root, "published-branch")
	info, err := os.Stat(branchPath)
	if err != nil {
		t.Fatalf("expected branch to remain published: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("published branch path is not a directory")
	}

	reopened, err := Open(root, "published-branch")
	if err != nil {
		t.Fatalf("published branch cannot be reopened: %v", err)
	}
	defer reopened.Close()

	state, err := reopened.State()
	if err != nil {
		t.Fatal(err)
	}
	if state["balance"] != 250 {
		t.Fatalf("expected balance 250, got %d", state["balance"])
	}
}

func TestBranchSnapshotAtHistoricalSequences(t *testing.T) {
	b, err := Create(t.TempDir(), "historical", "", 0, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	events := []engine.Event{
		{Type: "add", Key: "balance", Value: 200},
		{Type: "subtract", Key: "balance", Value: 50},
		{Type: "add", Key: "balance", Value: 100},
	}

	for _, event := range events {
		if err := b.Append(event); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name     string
		sequence uint64
		expected int64
	}{
		{"initial state", 0, 1000},
		{"after first event", 1, 1200},
		{"middle of history", 2, 1150},
		{"latest state", 3, 1250},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state, err := b.SnapshotAt(tt.sequence)
			if err != nil {
				t.Fatal(err)
			}

			if state["balance"] != tt.expected {
				t.Fatalf(
					"expected balance %d at sequence %d, got %d",
					tt.expected,
					tt.sequence,
					state["balance"],
				)
			}
		})
	}
}

func TestBranchSnapshotAtRejectsFutureSequence(t *testing.T) {
	b, err := Create(t.TempDir(), "historical-future", "", 0, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	if err := b.Append(engine.Event{
		Type:  "add",
		Key:   "balance",
		Value: 100,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := b.SnapshotAt(2); err == nil {
		t.Fatal("expected an error for a sequence beyond the event history")
	}
}
