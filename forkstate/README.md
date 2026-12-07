# FORKSTATE

**A branchable execution runtime for deterministic state machines.**

FORKSTATE records ordered events, reconstructs application state, and allows
independent execution paths to be created from existing points in an execution
history.

Instead of testing only one possible sequence of events, developers can explore
alternative futures without changing the original execution.

## Core model

```text
Initial State
     |
     v
 Ordered Events
     |
     v
   Main
     |
     +-------------------+
     |                   |
     v                   v
 Experiment A        Experiment B
     |                   |
     v                   v
  State A              State B
     |                   |
     +---------+---------+
               |
               v
          Comparison
```

## Current capabilities

- Deterministic state transitions.
- Ordered JSONL event persistence.
- State reconstruction through replay.
- SHA-256 state hashing.
- Ordered SHA-256 history hashing with persisted sidecar verification.
- Durable validated snapshots with replay fallback.
- Independent execution branches.
- Multi-generation branch forking.
- Historical forking at a selected event sequence.
- Atomic promotion of eligible child branches into their parent.
- State comparison and difference reporting.
- File locking and concurrent append protection.
- Strict event-record validation and canonical lock identity across symlink
  aliases.
- Archive, safe leaf deletion, bounded export/import, and a public Go API.
- In-memory replay for application-defined state and event types.

## Requirements

- Go 1.26.10 or compatible toolchain.
- Linux or another supported environment for the current storage locking
  implementation.

## Build and test

```bash
go build ./...
go test -race ./...
go vet ./...
```

Build the CLI:

```bash
go build -o forkstate ./cmd/forkstate
```

## Quick start

```bash
./forkstate init my-project

./forkstate event append my-project main set balance 100000
./forkstate event append my-project main add balance 20000

./forkstate branch fork my-project main alternative

./forkstate event append my-project alternative subtract balance 15000

./forkstate state my-project main
./forkstate state my-project alternative

./forkstate compare my-project main alternative

./forkstate history hash my-project main
./forkstate history verify my-project main
```

## Branch forking and promotion

Fork: `./forkstate branch fork my-project main experiment`

Historical fork: `./forkstate branch fork my-project main experiment --at 2`

Promote: `./forkstate branch promote my-project main experiment`

Promotion requires a head-forked child and an unchanged parent. Historical and stale forks are rejected. Promotion atomically replaces the parent event log while preserving the child.

## Demonstrations

- [Banking execution experiment](examples/banking/README.md)
- [Custom application state replay](examples/custom-state/README.md)
- [SACCO loan-rate scenario demo](examples/sacco-scenarios/README.md)

## Current scope

FORKSTATE currently operates on deterministic integer-valued state maps and
generic `set`, `add`, and `subtract` events.

It is an execution-runtime foundation, not yet a general-purpose snapshotting
system for arbitrary operating-system processes.

See the examples and source code for the current implementation boundaries.

## Engineering status

FORKSTATE is currently pre-1.0. The implemented local-filesystem guarantees,
known limitations, and release blockers are recorded in:

- [Engineering readiness audit](docs/engineering-readiness-audit.md)
- [Implementation roadmap](docs/implementation-roadmap.md)
- [Storage format](docs/storage-format.md)
- [Durability and recovery](docs/durability.md)
- [Determinism](docs/determinism.md)
- [Security status](docs/security.md)
- [Go API reference](docs/api-reference.md)
- [Branch lifecycle](docs/branching.md)
- [Compatibility and transfer](docs/compatibility.md)
- [Performance](docs/performance.md)
