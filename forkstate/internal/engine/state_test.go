package engine

import (
	"math"
	"reflect"
	"testing"
)

func TestApplySet(t *testing.T) {
	initial := State{}
	event := Event{
		Type:  "set",
		Key:   "balance",
		Value: 100,
	}

	result, err := Apply(initial, event)
	if err != nil {
		t.Fatal(err)
	}

	if result["balance"] != 100 {
		t.Fatalf("expected balance 100, got %d", result["balance"])
	}
}

func TestApplyAddAndSubtract(t *testing.T) {
	initial := State{"balance": 100}

	events := []Event{
		{Type: "add", Key: "balance", Value: 50},
		{Type: "subtract", Key: "balance", Value: 30},
	}

	current := initial

	for _, event := range events {
		var err error
		current, err = Apply(current, event)
		if err != nil {
			t.Fatal(err)
		}
	}

	if current["balance"] != 120 {
		t.Fatalf("expected balance 120, got %d", current["balance"])
	}
}

func TestApplyDoesNotMutateOriginalState(t *testing.T) {
	initial := State{"balance": 100}

	_, err := Apply(initial, Event{
		Type:  "add",
		Key:   "balance",
		Value: 50,
	})
	if err != nil {
		t.Fatal(err)
	}

	if initial["balance"] != 100 {
		t.Fatal("original state was modified")
	}
}

func TestReplayIsDeterministic(t *testing.T) {
	initial := State{"balance": 100}

	events := []Event{
		{Sequence: 1, Type: "add", Key: "balance", Value: 50},
		{Sequence: 2, Type: "subtract", Key: "balance", Value: 30},
		{Sequence: 3, Type: "add", Key: "balance", Value: 10},
	}

	first, err := Replay(initial, events)
	if err != nil {
		t.Fatal(err)
	}

	second, err := Replay(initial, events)
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(first, second) {
		t.Fatalf("replay produced different states: %v vs %v", first, second)
	}

	if first["balance"] != 130 {
		t.Fatalf("expected balance 130, got %d", first["balance"])
	}
}

func TestReplayRejectsInvalidSequence(t *testing.T) {
	events := []Event{
		{Sequence: 1, Type: "add", Key: "balance", Value: 10},
		{Sequence: 3, Type: "add", Key: "balance", Value: 20},
	}

	_, err := Replay(State{}, events)
	if err == nil {
		t.Fatal("expected invalid sequence error")
	}
}

func TestApplyRejectsOverflow(t *testing.T) {
	initial := State{"balance": math.MaxInt64}

	_, err := Apply(initial, Event{
		Type:  "add",
		Key:   "balance",
		Value: 1,
	})

	if err == nil {
		t.Fatal("expected overflow error")
	}
}

func TestApplyRejectsUnknownOperation(t *testing.T) {
	_, err := Apply(State{}, Event{
		Type: "multiply",
		Key:  "balance",
	})

	if err == nil {
		t.Fatal("expected unsupported event error")
	}
}

func TestReplayRejectsInvalidEvent(t *testing.T) {
	_, err := Replay(State{}, []Event{
		{Sequence: 1, Type: "set", Key: ""},
	})
	if err == nil {
		t.Fatal("expected invalid event error")
	}
}

func TestApplyRejectsOversizedKey(t *testing.T) {
	_, err := Apply(State{}, Event{
		Type: "set",
		Key:  string(make([]byte, maxEventKeySize+1)),
	})
	if err == nil {
		t.Fatal("expected oversized key error")
	}
}
