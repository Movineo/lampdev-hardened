# FORKSTATE Engineering Readiness Audit

Date: 2026-11-13

## Executive summary

FORKSTATE is a small deterministic state-machine runtime built around an
integer-map reference engine, JSONL event logs, filesystem sidecar locks, and
branch directories. The current implementation is a useful prototype and has
good unit coverage for its existing behavior. It is not yet a v1.0 release:
the public package boundary, durable snapshots, history integrity, process
concurrency evidence, resource controls, CI, licensing, and release artifacts
are absent.

The current branch is based on `b43d04f` (`feat: add atomic branch promotion`).
The working tree was clean before this audit.

## Current architecture

```text
CLI (cmd/forkstate)
  -> branch package
       -> engine (State, Event, Apply, Replay, Hash, Diff)
       -> store (JSONL Log, sidecar flock, atomic replacement, transactions)
  -> filesystem project/.forkstate/branches/<name>/
       metadata.json
       base-state.json
       events.jsonl
       events.jsonl.lock
```

`engine.State` is `map[string]int64`. Events support `set`, `add`, and
`subtract`. A branch stores an immutable base state plus local events. Branch
forking copies the reconstructed state and records the source sequence.
Promotion is intentionally conservative: only a head fork with an unchanged
parent can replace the parent's event history.

## Implemented functionality

- Deterministic replay with contiguous sequences starting at one.
- Canonical state hashing by sorted keys and length-prefixed key/value bytes.
- Integer overflow and underflow checks for arithmetic events.
- JSONL append and reload with a maximum record size.
- Incomplete trailing record recovery and complete-record corruption errors.
- Stable sidecar lock files and `flock`-based cross-handle serialization.
- Atomic event-log replacement through a synced temporary file and rename.
- Deterministic multi-log lock ordering for promotion transactions.
- Branch creation, multi-generation and historical forks.
- Branch state, historical state, comparison, and conservative promotion.
- CLI commands for initialization, append, fork, list, show, log, state,
  comparison, promotion, and version.
- Banking demonstration.

## Verified guarantees

The baseline commands below passed on this Linux environment:

```text
go test -race -count=1 ./...
go vet ./...
go build ./...
gofmt -l .
git diff --check
bash -n examples/banking/run.sh
```

The tests verify goroutine-level append serialization, cross-handle append
serialization, duplicate branch creation rejection, atomic replacement
visibility, arithmetic overflow rejection, and several partial-write recovery
cases.

## Unverified assumptions and limitations

- Durability has only been exercised through injected `Sync` errors; there is
  no power-loss or crash harness.
- `flock` and directory synchronization behavior is only tested on the current
  local Linux filesystem. Network filesystems and non-Linux platforms are not
  established as supported.
- Lock identity is normalized with absolute/clean paths only in transactions;
  symlink aliases can still name distinct sidecar lock paths.
- A JSONL record without a terminating newline is treated as an incomplete
  record and discarded. This is safe only when newline publication is the
  commit convention and must be documented as such.
- Existing JSON decoding accepts unknown fields and does not encode a schema
  version or history hash.
- State hashes identify state only; there is no ordered history hash.
- Snapshots are in-memory reconstruction helpers, not persisted snapshots.
- There is no exported package for external Go applications.
- There are no branch archive, rename, delete, import, or export operations.
- CLI errors use one generic exit status and inspection output is human-only.
- There are no configured event/log/replay resource limits beyond one event
  record size.
- Project and branch filesystem boundaries have not been hardened against
  symlink replacement races.
- No license, changelog, security policy, supported-platform matrix, or CI
  workflow is present.

## Actual defects and high-risk areas

### Storage and publication

1. Sidecar lock paths can diverge when the same log is opened through
   symlinked directories or aliases. Independent processes can then coordinate
   through different lock inodes.
2. Temporary-file cleanup errors are ignored in several failure paths.
3. Atomic replacement reports a directory-sync failure after publication, but
   the recovery semantics for that ambiguous outcome are not formalized.
4. Open/create modes and metadata files use permissive `0644`/`0755` defaults
   without a documented security policy.

### Event and execution integrity

1. Event JSON has no explicit schema version and unknown JSON fields are
   silently accepted.
2. State and history integrity are separate; an event can be modified while
   retaining valid sequence numbers and still load successfully.
3. Replay has no configurable event-count, byte, or time budget.
4. Empty and invalid key policy is only partly defined; there is no key size
   limit.

### Branch lifecycle

1. Branch metadata is not authenticated or tied to a project identity.
2. Parent metadata and fork state are validated during promotion, but lineage
   operations beyond promotion are missing.
3. Branch creation and deletion do not have a complete lifecycle protocol.

## Prioritized work packages

1. **Integrity and storage identity**: strict event decoding, canonical path
   resolution, explicit corruption errors, and tests for aliases and cleanup.
2. **History verification**: versioned canonical event encoding and a hash
   chain, with compatibility handling for existing logs.
3. **Durable snapshots**: validated on-disk snapshots with safe fallback to
   full replay.
4. **Process-level reliability**: subprocess append/promotion tests and
   fault-injection recovery tests.
5. **Public API**: stable exported package, inspectable errors, and examples.
6. **Branch lifecycle and CLI**: archive/delete/rename/export/import with safe
   path and confirmation semantics.
7. **Security and resource policy**: symlink policy, limits, permissions,
   import validation, and replay controls.
8. **Release engineering**: CI, benchmarks, documentation set, licensing
   decision, versioning, checksums, and support matrix.

## Release blockers

FORKSTATE should not be called v1.0 until the missing capabilities above are
implemented or explicitly declared out of scope. The highest-risk blockers
are history integrity, crash-recovery evidence, symlink-safe lock identity,
the public API, durable snapshots, resource controls, CI, and licensing.

## Current release posture

Status: **prototype / pre-1.0**.

Implemented behavior is suitable for controlled local use on the tested Linux
filesystem. Production durability, portability, adversarial filesystem
security, and v1.0 compatibility guarantees remain unproven.
