# Storage format

> **Legacy generic-FORKSTATE format notice:** the integer-map branch format
> below remains for the generic runtime and is preserved as legacy behavior.
> Payguard payment data uses versioned events in one `events.jsonl` stream per
> payment; see [mpesa-plan.md](mpesa-plan.md).

Each branch directory contains:

- `metadata.json`: branch version, name, parent, and fork sequence.
- `base-state.json`: the branch's initial integer state.
- `events.jsonl`: newline-delimited events with contiguous sequences starting
  at one.
- `events.jsonl.lock`: a stable sidecar inode used for local `flock`
  coordination.

An event is currently:

```json
{"sequence":1,"type":"set","key":"balance","value":100}
```

The newline is the publication marker for an append. A final record without a
newline is treated as an incomplete write and truncated during recovery.
Complete malformed records, invalid sequences, and unknown fields are
corruption/errors and are not discarded. Operation and key semantics are
validated when histories are replayed, so a syntactically valid but invalid
event remains inspectable for branch-level diagnostics.

Replacement histories are written to a temporary file, synced, renamed while
the sidecar lock is held, and followed by a directory sync. This is an
atomic-publication protocol on local filesystems that provide the documented
`rename` and directory-sync semantics; it is not a distributed transaction.

The format currently has no persisted history hash chain. The internal
snapshot subsystem now writes versioned `*.snapshot.json` files
with project/branch identity, sequence, state schema version, state hash,
prefix history hash, and state. Snapshot files are atomically published and
directory-synced. They are never trusted without validation against the event
history; invalid snapshots fall back to full replay. Branch and CLI integration
and persisted history-chain migration remain planned compatibility work.
