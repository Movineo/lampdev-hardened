# Custom application state

This runnable example uses an application-defined `Inventory` state and
`InventoryEvent` events with the public `forkstate.Replay` API.

Run it from the repository root:

```bash
go run ./examples/custom-state
```

Expected output:

```text
Starting inventory: 100 widgets
Shared history: sell 12, restock 5
Shared state: 93 widgets
Scenario A: sell 20 more -> 73 widgets
Scenario B: sell 50 more -> 43 widgets
The scenarios are replayed independently; neither changes the shared history.
```

The shared history is replayed with each scenario's different final event.
Each replay begins from the machine's initial state, so the two results are
independent. `Apply` copies the stock map before changing it, which keeps
previous states from being changed through the shared map.

This demonstrates custom typed state and in-memory what-if replay only. It
does not persist custom events, create durable branches, or use FORKSTATE's
snapshot and history-integrity storage. The existing [banking example](../banking/README.md)
demonstrates durable branches using the integer-map reference engine.
