package branch

import (
	"fmt"

	"github.com/Movineo/forkstate/internal/engine"
	"github.com/Movineo/forkstate/internal/store"
)

// Promote applies a head-forked child's events to its parent.
//
// Promotion preserves the child and atomically replaces the parent's complete
// event history. Historical forks and stale parents are rejected.
func Promote(parent, child *Branch) error {
	if parent == nil || child == nil {
		return fmt.Errorf("parent and child branches cannot be nil")
	}

	if parent == child {
		return fmt.Errorf("a branch cannot be promoted into itself")
	}

	if child.metadata.Parent != parent.metadata.Name {
		return fmt.Errorf(
			"branch %q is not a child of %q",
			child.metadata.Name,
			parent.metadata.Name,
		)
	}

	return withLifecycleLocks([]*Branch{parent, child}, func() error {
		return store.WithLogs([]*store.Log{parent.log, child.log}, func(tx *store.LogTransaction) error {
			parentEvents, err := tx.Read(parent.log)
			if err != nil {
				return fmt.Errorf("read parent history: %w", err)
			}

			childEvents, err := tx.Read(child.log)
			if err != nil {
				return fmt.Errorf("read child history: %w", err)
			}

			if child.metadata.ForkSequence != uint64(len(parentEvents)) {
				return fmt.Errorf(
					"cannot promote stale branch %q: fork sequence is %d, parent head is %d",
					child.metadata.Name,
					child.metadata.ForkSequence,
					len(parentEvents),
				)
			}

			parentState, err := engine.Replay(parent.baseState, parentEvents)
			if err != nil {
				return fmt.Errorf("replay parent state: %w", err)
			}

			if engine.Hash(parentState) != engine.Hash(child.baseState) {
				return fmt.Errorf("child base state does not match the current parent state")
			}

			childState, err := engine.Replay(child.baseState, childEvents)
			if err != nil {
				return fmt.Errorf("replay child state: %w", err)
			}

			// An empty child is a validated no-op.
			if len(childEvents) == 0 {
				return nil
			}

			promoted := append([]engine.Event(nil), parentEvents...)

			for i, event := range childEvents {
				event.Sequence = uint64(len(parentEvents)) + uint64(i) + 1
				promoted = append(promoted, event)
			}

			// Validate the exact history that will be published.
			promotedState, err := engine.Replay(parent.baseState, promoted)
			if err != nil {
				return fmt.Errorf("validate promoted history: %w", err)
			}

			if engine.Hash(promotedState) != engine.Hash(childState) {
				return fmt.Errorf("promoted history does not reproduce the child state")
			}

			if err := tx.Replace(parent.log, promoted); err != nil {
				return fmt.Errorf("publish promoted history: %w", err)
			}

			return nil
		})
	})
}
