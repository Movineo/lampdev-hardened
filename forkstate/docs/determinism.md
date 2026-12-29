# Determinism

> **Legacy generic-engine notice:** the integer-map replay described below is
> separate from Payguard's versioned payment reducer. Payguard replay uses
> typed payment events, rejects callback-only confirmation, and preserves
> the replayed state/hash for timeline and reconciliation verification.

The reference engine applies `set`, `add`, and `subtract` events to
`map[string]int64` state. Replay requires sequence `1, 2, ...` with no gaps.
Arithmetic overflow and underflow are rejected.

State hashes sort keys and encode each key length, key bytes, and signed value
in a fixed big-endian representation before hashing with SHA-256. Map iteration
therefore cannot change a state hash.

The state hash identifies only the resulting state. It does not identify the
ordered history that produced it. `engine.HistoryHash` separately computes a
versioned SHA-256 chain over the ordered events, starting from 32 zero bytes.
The chain includes each event's sequence, type, key, and signed value using
length-prefixed canonical encoding. `engine.VerifyHistory` detects event
modification, reordering, insertion, deletion, and invalid sequences.

The history hash is currently computed on demand and is not persisted in the
JSONL format. A persisted integrity record and CLI verification command remain
planned compatibility work.

Replay is deterministic only for the supported pure engine operations.
Applications must keep external side effects outside replay or make them
idempotent and explicitly controlled by the application.
