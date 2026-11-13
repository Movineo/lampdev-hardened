package engine

import (
	"fmt"
	"math"
)

const maxEventKeySize = 64 * 1024

// State represents the application state managed by FORKSTATE.
type State map[string]int64

// Event represents a deterministic state transition.
type Event struct {
	Sequence uint64 `json:"sequence"`
	Type     string `json:"type"`
	Key      string `json:"key"`
	Value    int64  `json:"value"`
}

// ValidateEvent checks the structural validity of an event without applying it.
func ValidateEvent(event Event) error {
	if event.Key == "" {
		return fmt.Errorf("event key cannot be empty")
	}
	if len(event.Key) > maxEventKeySize {
		return fmt.Errorf(
			"event key exceeds maximum size of %d bytes",
			maxEventKeySize,
		)
	}

	switch event.Type {
	case "set", "add", "subtract":
		return nil
	default:
		return fmt.Errorf("unsupported event type %q", event.Type)
	}
}

// Clone returns an independent copy of a state.
func (s State) Clone() State {
	clone := make(State, len(s))

	for key, value := range s {
		clone[key] = value
	}

	return clone
}

// Apply applies one event without modifying the original state.
func Apply(state State, event Event) (State, error) {
	if err := ValidateEvent(event); err != nil {
		return nil, err
	}

	next := state.Clone()
	current := next[event.Key]

	switch event.Type {
	case "set":
		next[event.Key] = event.Value

	case "add":
		if event.Value > 0 && current > math.MaxInt64-event.Value {
			return nil, fmt.Errorf("integer overflow on key %q", event.Key)
		}
		if event.Value < 0 && current < math.MinInt64-event.Value {
			return nil, fmt.Errorf("integer underflow on key %q", event.Key)
		}

		next[event.Key] = current + event.Value

	case "subtract":
		if event.Value == math.MinInt64 {
			return nil, fmt.Errorf("cannot subtract minimum int64 value")
		}

		delta := -event.Value

		if delta > 0 && current > math.MaxInt64-delta {
			return nil, fmt.Errorf("integer overflow on key %q", event.Key)
		}
		if delta < 0 && current < math.MinInt64-delta {
			return nil, fmt.Errorf("integer underflow on key %q", event.Key)
		}

		next[event.Key] = current + delta

	default:
		return nil, fmt.Errorf("unsupported event type %q", event.Type)
	}

	return next, nil
}

// Replay reconstructs state from an initial state and ordered events.
// Event sequences must start at 1 and be contiguous.
func Replay(initial State, events []Event) (State, error) {
	current := initial.Clone()

	for i, event := range events {
		expected := uint64(i) + 1

		if event.Sequence != expected {
			return nil, fmt.Errorf(
				"invalid event sequence: expected %d, got %d",
				expected,
				event.Sequence,
			)
		}

		if err := ValidateEvent(event); err != nil {
			return nil, fmt.Errorf("event %d is invalid: %w", event.Sequence, err)
		}

		next, err := Apply(current, event)
		if err != nil {
			return nil, fmt.Errorf(
				"event %d failed: %w",
				event.Sequence,
				err,
			)
		}

		current = next
	}

	return current, nil
}
