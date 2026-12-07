package main

import (
	"fmt"
	"os"

	"github.com/Movineo/forkstate"
)

type Inventory struct {
	Stock map[string]int
}

type InventoryEvent struct {
	Type     string
	SKU      string
	Quantity int
}

type InventoryMachine struct{}

func (InventoryMachine) InitialState() Inventory {
	return Inventory{Stock: map[string]int{"widget": 100}}
}

func (InventoryMachine) Apply(state Inventory, event InventoryEvent) (Inventory, error) {
	if event.SKU == "" || event.Quantity <= 0 {
		return Inventory{}, fmt.Errorf("event requires a SKU and positive quantity")
	}

	next := Inventory{Stock: make(map[string]int, len(state.Stock))}
	for sku, quantity := range state.Stock {
		next.Stock[sku] = quantity
	}

	switch event.Type {
	case "restock":
		next.Stock[event.SKU] += event.Quantity
	case "sell":
		if next.Stock[event.SKU] < event.Quantity {
			return Inventory{}, fmt.Errorf("insufficient stock for %q", event.SKU)
		}
		next.Stock[event.SKU] -= event.Quantity
	default:
		return Inventory{}, fmt.Errorf("unsupported event type %q", event.Type)
	}

	return next, nil
}

var sharedHistory = []InventoryEvent{
	{Type: "sell", SKU: "widget", Quantity: 12},
	{Type: "restock", SKU: "widget", Quantity: 5},
}

func runScenarios() (Inventory, Inventory, Inventory, error) {
	scenarioA := append([]InventoryEvent(nil), sharedHistory...)
	scenarioA = append(scenarioA, InventoryEvent{
		Type: "sell", SKU: "widget", Quantity: 20,
	})

	scenarioB := append([]InventoryEvent(nil), sharedHistory...)
	scenarioB = append(scenarioB, InventoryEvent{
		Type: "sell", SKU: "widget", Quantity: 50,
	})

	machine := InventoryMachine{}
	sharedState, err := forkstate.Replay(machine, sharedHistory)
	if err != nil {
		return Inventory{}, Inventory{}, Inventory{}, fmt.Errorf("replay shared history: %w", err)
	}
	stateA, err := forkstate.Replay(machine, scenarioA)
	if err != nil {
		return Inventory{}, Inventory{}, Inventory{}, fmt.Errorf("replay scenario A: %w", err)
	}
	stateB, err := forkstate.Replay(machine, scenarioB)
	if err != nil {
		return Inventory{}, Inventory{}, Inventory{}, fmt.Errorf("replay scenario B: %w", err)
	}
	return sharedState, stateA, stateB, nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func run() error {
	sharedState, stateA, stateB, err := runScenarios()
	if err != nil {
		return err
	}
	fmt.Println("Starting inventory: 100 widgets")
	fmt.Println("Shared history: sell 12, restock 5")
	fmt.Printf("Shared state: %d widgets\n", sharedState.Stock["widget"])
	fmt.Printf("Scenario A: sell 20 more -> %d widgets\n", stateA.Stock["widget"])
	fmt.Printf("Scenario B: sell 50 more -> %d widgets\n", stateB.Stock["widget"])
	fmt.Println("The scenarios are replayed independently; neither changes the shared history.")
	return nil
}
