package engine

import "testing"

func TestDiffDetectsChanges(t *testing.T) {
	before := State{
		"balance": 1000,
		"stock":   50,
		"orders":  10,
	}

	after := State{
		"balance":  700,
		"stock":    50,
		"payments": 5,
	}

	changes := Diff(before, after)

	if len(changes) != 3 {
		t.Fatalf("expected 3 changes, got %d", len(changes))
	}

	expected := map[string]string{
		"balance":  "changed",
		"orders":   "removed",
		"payments": "added",
	}

	for _, change := range changes {
		if expected[change.Key] != change.Kind {
			t.Errorf(
				"unexpected change for %s: got %s",
				change.Key,
				change.Kind,
			)
		}
	}
}

func TestDiffIdenticalStates(t *testing.T) {
	state := State{
		"balance": 1000,
		"stock":   50,
	}

	if changes := Diff(state, state.Clone()); len(changes) != 0 {
		t.Fatalf("expected no changes, got %d", len(changes))
	}
}
