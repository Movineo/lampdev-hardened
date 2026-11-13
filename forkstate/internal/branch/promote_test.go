package branch

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Movineo/forkstate/internal/engine"
)

func createPromotionBranches(t *testing.T) (string, *Branch, *Branch) {
	t.Helper()

	root := t.TempDir()

	parent, err := Create(root, "main", "", 0, engine.State{
		"balance": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Close() })

	if err := parent.Append(engine.Event{
		Type: "add", Key: "balance", Value: 200,
	}); err != nil {
		t.Fatal(err)
	}

	state, sequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	child, err := Create(root, "experiment", "main", sequence, state)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Close() })

	return root, parent, child
}

func TestPromoteAppliesChildEventsAndPreservesChild(t *testing.T) {
	root, parent, child := createPromotionBranches(t)

	if err := child.Append(engine.Event{
		Type: "subtract", Key: "balance", Value: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if err := child.Append(engine.Event{
		Type: "add", Key: "balance", Value: 50,
	}); err != nil {
		t.Fatal(err)
	}

	if err := Promote(parent, child); err != nil {
		t.Fatal(err)
	}

	parentState, parentSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if parentState["balance"] != 950 {
		t.Fatalf("parent balance = %d, want 950", parentState["balance"])
	}
	if parentSequence != 3 {
		t.Fatalf("parent sequence = %d, want 3", parentSequence)
	}

	parentEvents, err := parent.ReadEvents()
	if err != nil {
		t.Fatal(err)
	}
	for i, event := range parentEvents {
		if event.Sequence != uint64(i+1) {
			t.Fatalf("parent event %d has sequence %d", i, event.Sequence)
		}
	}

	childState, childSequence, err := child.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if childState["balance"] != 950 || childSequence != 2 {
		t.Fatalf("child changed after promotion: state=%v sequence=%d", childState, childSequence)
	}

	reopened, err := Open(root, "main")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	reopenedState, reopenedSequence, err := reopened.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if reopenedState["balance"] != 950 || reopenedSequence != 3 {
		t.Fatalf("reopened parent state=%v sequence=%d", reopenedState, reopenedSequence)
	}
}

func TestPromoteRejectsStaleParent(t *testing.T) {
	_, parent, child := createPromotionBranches(t)

	if err := child.Append(engine.Event{
		Type: "add", Key: "balance", Value: 50,
	}); err != nil {
		t.Fatal(err)
	}

	if err := parent.Append(engine.Event{
		Type: "add", Key: "balance", Value: 25,
	}); err != nil {
		t.Fatal(err)
	}

	before, _, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	err = Promote(parent, child)
	if err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale-parent error, got %v", err)
	}

	after, _, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("parent changed after rejected promotion: before=%v after=%v", before, after)
	}
}

func TestPromoteRejectsHistoricalFork(t *testing.T) {
	root := t.TempDir()

	parent, err := Create(root, "main", "", 0, engine.State{"balance": 100})
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	if err := parent.Append(engine.Event{
		Type: "add", Key: "balance", Value: 10,
	}); err != nil {
		t.Fatal(err)
	}

	historical, err := Create(root, "historical", "main", 0, engine.State{"balance": 100})
	if err != nil {
		t.Fatal(err)
	}
	defer historical.Close()

	if err := historical.Append(engine.Event{
		Type: "add", Key: "balance", Value: 20,
	}); err != nil {
		t.Fatal(err)
	}

	if err := Promote(parent, historical); err == nil {
		t.Fatal("expected historical fork promotion to fail")
	}
}

func TestPromoteEmptyChildIsNoOp(t *testing.T) {
	_, parent, child := createPromotionBranches(t)

	before, beforeSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := Promote(parent, child); err != nil {
		t.Fatal(err)
	}

	after, afterSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(before, after) || beforeSequence != afterSequence {
		t.Fatalf("empty promotion changed parent: before=%v/%d after=%v/%d",
			before, beforeSequence, after, afterSequence)
	}
}

func TestPromoteRejectsDifferentParent(t *testing.T) {
	root := t.TempDir()

	parent, err := Create(root, "main", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()

	other, err := Create(root, "other", "", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()

	child, err := Create(root, "child", "other", 0, engine.State{})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()

	if err := Promote(parent, child); err == nil {
		t.Fatal("expected unrelated parent promotion to fail")
	}
}

func TestPromoteInvalidChildHistoryLeavesParentUnchanged(t *testing.T) {
	root, parent, child := createPromotionBranches(t)

	if err := child.Close(); err != nil {
		t.Fatal(err)
	}

	childLog := filepath.Join(root, "experiment", "events.jsonl")
	data := []byte("{\"sequence\":1,\"type\":\"not-an-event\",\"key\":\"balance\",\"value\":10}\n")
	if err := os.WriteFile(childLog, data, 0644); err != nil {
		t.Fatal(err)
	}

	child, err := Open(root, "experiment")
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()

	before, beforeSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if err := Promote(parent, child); err == nil {
		t.Fatal("expected invalid child history to fail")
	}

	after, afterSequence, err := parent.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(before, after) || beforeSequence != afterSequence {
		t.Fatalf("parent changed after failed promotion: before=%v/%d after=%v/%d",
			before, beforeSequence, after, afterSequence)
	}
}

func TestPromoteRejectsNilAndSameBranch(t *testing.T) {
	_, parent, child := createPromotionBranches(t)

	if err := Promote(nil, child); err == nil {
		t.Fatal("expected nil parent error")
	}
	if err := Promote(parent, nil); err == nil {
		t.Fatal("expected nil child error")
	}
	if err := Promote(parent, parent); err == nil {
		t.Fatal("expected self-promotion error")
	}
}

func TestPromoteRacesSafelyWithParentAppend(t *testing.T) {
	const iterations = 32

	for iteration := 0; iteration < iterations; iteration++ {
		t.Run(fmt.Sprintf("iteration-%02d", iteration), func(t *testing.T) {
			_, parent, child := createPromotionBranches(t)

			if err := child.Append(engine.Event{
				Type: "add", Key: "balance", Value: 50,
			}); err != nil {
				t.Fatal(err)
			}

			start := make(chan struct{})
			var wg sync.WaitGroup

			var appendErr error
			var promoteErr error

			wg.Add(2)

			go func() {
				defer wg.Done()
				<-start

				appendErr = parent.Append(engine.Event{
					Type: "add", Key: "balance", Value: 7,
				})
			}()

			go func() {
				defer wg.Done()
				<-start

				promoteErr = Promote(parent, child)
			}()

			close(start)
			wg.Wait()

			if appendErr != nil {
				t.Fatalf("concurrent parent append failed: %v", appendErr)
			}

			if promoteErr != nil && !strings.Contains(promoteErr.Error(), "stale") {
				t.Fatalf("unexpected promotion error: %v", promoteErr)
			}

			parentState, parentSequence, err := parent.Snapshot()
			if err != nil {
				t.Fatal(err)
			}

			switch {
			case promoteErr == nil:
				if parentState["balance"] != 1257 || parentSequence != 3 {
					t.Fatalf(
						"promotion-first result = %v/%d; want balance 1257, sequence 3",
						parentState, parentSequence,
					)
				}

			case strings.Contains(promoteErr.Error(), "stale"):
				if parentState["balance"] != 1207 || parentSequence != 2 {
					t.Fatalf(
						"append-first result = %v/%d; want balance 1207, sequence 2",
						parentState, parentSequence,
					)
				}
			}

			events, err := parent.ReadEvents()
			if err != nil {
				t.Fatal(err)
			}

			for i, event := range events {
				if event.Sequence != uint64(i+1) {
					t.Fatalf(
						"event %d has sequence %d; expected %d",
						i, event.Sequence, i+1,
					)
				}
			}

			childState, childSequence, err := child.Snapshot()
			if err != nil {
				t.Fatal(err)
			}

			if childState["balance"] != 1250 || childSequence != 1 {
				t.Fatalf(
					"child changed during promotion race: state=%v sequence=%d",
					childState, childSequence,
				)
			}
		})
	}
}
