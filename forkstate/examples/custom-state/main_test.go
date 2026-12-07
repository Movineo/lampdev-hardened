package main

import (
	"testing"

	"github.com/Movineo/forkstate"
)

func TestRunScenariosReplaysIndependentHistories(t *testing.T) {
	_, stateA, stateB, err := runScenarios()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := stateA.Stock["widget"], 73; got != want {
		t.Fatalf("scenario A stock = %d, want %d", got, want)
	}
	if got, want := stateB.Stock["widget"], 43; got != want {
		t.Fatalf("scenario B stock = %d, want %d", got, want)
	}
}

func TestReplayRejectsInsufficientStock(t *testing.T) {
	_, _, _, err := runScenarios()
	if err != nil {
		t.Fatal(err)
	}

	_, err = forkstate.Replay(
		InventoryMachine{},
		[]InventoryEvent{{Type: "sell", SKU: "widget", Quantity: 101}},
	)
	if err == nil {
		t.Fatal("expected sale exceeding available stock to fail")
	}
}
