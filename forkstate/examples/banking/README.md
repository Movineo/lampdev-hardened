# Banking Execution Experiment

This experiment demonstrates FORKSTATE's branchable execution model using
a simple account-balance state machine.

## Scenario

A bank account starts with KSh 100,000.

The shared execution history is:

| Sequence | Event | Amount | Balance |
|---|---|---:|---:|
| 1 | Initial balance | 100,000 | 100,000 |
| 2 | Deposit | +20,000 | 120,000 |
| 3 | Withdrawal | -10,000 | 110,000 |

At this point, the execution is forked into two independent alternatives.

### Experiment A

Withdraw another KSh 15,000.

Expected balance: **KSh 95,000**.

### Experiment B

Deposit another KSh 30,000.

Expected balance: **KSh 140,000**.

The original `main` branch remains at KSh 110,000.

## Run

From the repository root:

```bash
chmod +x examples/banking/run.sh
./examples/banking/run.sh
```

You may supply a different project directory:

```bash
./examples/banking/run.sh /tmp/forkstate-banking-experiment
```

The script refuses to overwrite an existing project.

## What this demonstrates

1. Ordered events reconstruct application state.
2. A branch captures a point-in-time state of its source.
3. Branches can evolve independently.
4. A branch can be compared against another branch.
5. Alternative execution paths do not mutate their parent.

## Important implementation detail

A child branch stores its own post-fork events. Its metadata records its parent
and the parent's local event sequence at the fork point.

The child's event log does not duplicate its ancestors' event history.

This is a demonstration of branchable deterministic state transitions,
not a complete banking system. It does not yet model transaction authorization,
insufficient funds, overdrafts, concurrent account operations, or real money.
