package engine

import "testing"

func TestHashIsDeterministic(t *testing.T) {
	a := State{
		"balance": 1000,
		"stock":   50,
	}

	b := State{
		"stock":   50,
		"balance": 1000,
	}

	if Hash(a) != Hash(b) {
		t.Fatal("identical states produced different hashes")
	}
}

func TestDifferentStatesProduceDifferentHashes(t *testing.T) {
	a := State{"balance": 1000}
	b := State{"balance": 900}

	if Hash(a) == Hash(b) {
		t.Fatal("different states produced identical hashes")
	}
}

func TestEmptyStatesHaveSameHash(t *testing.T) {
	if Hash(State{}) != Hash(nil) {
		t.Fatal("empty states should have identical hashes")
	}
}

func TestHistoryHashIsDeterministic(t *testing.T) {
	events := []Event{
		{Sequence: 1, Type: "set", Key: "balance", Value: 100},
		{Sequence: 2, Type: "add", Key: "balance", Value: 50},
	}

	first, err := HistoryHash(events)
	if err != nil {
		t.Fatal(err)
	}
	second, err := HistoryHash(append([]Event(nil), events...))
	if err != nil {
		t.Fatal(err)
	}

	if first != second {
		t.Fatalf("history hashes differ: %s and %s", first, second)
	}
}

func TestHistoryHashDetectsTampering(t *testing.T) {
	events := []Event{
		{Sequence: 1, Type: "set", Key: "balance", Value: 100},
		{Sequence: 2, Type: "add", Key: "balance", Value: 50},
	}

	expected, err := HistoryHash(events)
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string][]Event{
		"modification": {
			{Sequence: 1, Type: "set", Key: "balance", Value: 101},
			{Sequence: 2, Type: "add", Key: "balance", Value: 50},
		},
		"reordering": {
			{Sequence: 1, Type: "add", Key: "balance", Value: 50},
			{Sequence: 2, Type: "set", Key: "balance", Value: 100},
		},
		"insertion": {
			{Sequence: 1, Type: "set", Key: "balance", Value: 100},
			{Sequence: 2, Type: "add", Key: "balance", Value: 10},
			{Sequence: 3, Type: "add", Key: "balance", Value: 50},
		},
		"deletion": {
			{Sequence: 1, Type: "set", Key: "balance", Value: 100},
		},
	}

	for name, tampered := range tests {
		t.Run(name, func(t *testing.T) {
			if err := VerifyHistory(tampered, expected); err == nil {
				t.Fatal("expected tampered history to fail verification")
			}
		})
	}
}

func TestHistoryHashRejectsInvalidSequenceAndEvent(t *testing.T) {
	tests := []struct {
		name   string
		events []Event
	}{
		{
			name: "sequence",
			events: []Event{
				{Sequence: 2, Type: "set", Key: "balance", Value: 100},
			},
		},
		{
			name: "event",
			events: []Event{
				{Sequence: 1, Type: "unknown", Key: "balance", Value: 100},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := HistoryHash(test.events); err == nil {
				t.Fatal("expected history hash validation error")
			}
		})
	}
}
