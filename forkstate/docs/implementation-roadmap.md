# FORKSTATE Implementation Roadmap

This roadmap is dependency-aware and deliberately favors small, verifiable
increments over a broad rewrite.

## Milestone 1: Integrity and storage identity

Dependencies: none.

- Normalize log paths through existing filesystem symlinks before deriving the
  event and lock paths.
- Add strict event decoding and an explicit schema/version compatibility rule.
- Preserve the newline commit convention and distinguish incomplete trailing
  data from complete corruption.
- Add alias, malformed JSON, size-limit, and cleanup-path tests.
- Document local-filesystem and `flock` limitations.

Exit criteria: no supported path alias can create a second lock inode for one
log, and malformed complete records are never discarded.

## Milestone 2: Ordered history integrity

Dependencies: Milestone 1.

- Define canonical event bytes.
- Add a versioned history format or sidecar integrity metadata without
  breaking existing projects.
- Implement history hash-chain verification and tamper tests for mutation,
  reordering, insertion, deletion, and broken links.

Exit criteria: state hash and history hash are distinct, documented concepts.

Completed: canonical ordered history hashes are persisted beside event logs,
updated after appends and atomic replacements, and checked explicitly through
the Go API and CLI. Legacy logs remain readable and report a missing-integrity
error when verification is requested.

## Milestone 3: Durable snapshots

Dependencies: Milestones 1 and 2.

- Define snapshot metadata containing project/branch identity, sequence,
  schema version, state hash, and history information.
- Write and sync snapshots atomically.
- Validate snapshots before use and fall back to full replay on invalid data.
- Add list, verify, historical reconstruction, cleanup, and benchmarks.

Initial implementation: `internal/snapshot` now provides atomic create/load,
validation, reconstruction, safe full-replay fallback, listing, and cleanup.
Snapshots contain project and branch identity, sequence, schema version, state
hash, and prefix history hash. Invalid snapshots are rejected rather than
trusted.

Exit criteria: snapshot reconstruction matches full replay in state and hash;
branch and CLI integration, fallback selection, and benchmarks remain.

## Milestone 4: Process-level reliability

Dependencies: Milestones 1-3.

- Spawn independent processes for append, read, branch creation, and
  promotion races.
- Add crash/fault-injection coverage for append and replacement publication.
- Define ambiguous post-rename outcomes and recovery behavior.

Exit criteria: no lost committed events, duplicate sequences, or lock-order
deadlocks in supported local-filesystem scenarios.

## Milestone 5: Public Go API

Dependencies: Milestones 1-3.

- Add a stable exported package that owns project and branch lifecycle.
- Expose immutable copies, context-aware operations where meaningful, and
  inspectable sentinel/wrapped errors.
- Keep the integer-map engine as the reference implementation.
- Add a separate-application example and API documentation.

Initial implementation: the root `github.com/Movineo/forkstate` package now
supports project creation/opening, branch opening/forking, append, state and
historical reconstruction, comparison, promotion, and history-hash access
without exposing internal maps or packages. It also exposes durable snapshot
creation, listing, verification, and replay fallback. See
`docs/api-reference.md`.

Exit criteria: an external Go module can also snapshot, verify, and
export/import without importing `internal`.

## Milestone 6: Branch lifecycle and CLI

Dependencies: Milestones 3-5.

- Implement rename, archive, safe delete, export, and import.
- Add verification and machine-readable inspection commands.
- Define stable exit codes, confirmation, dry-run, and path validation.

Initial implementation: `history hash` and `history verify` now expose the
implemented ordered-history integrity functions. Branch archive and safe
leaf-delete commands are also implemented with shared lifecycle locking.
See `docs/branching.md` for the supported lifecycle semantics.
Strict branch export/import is also available through the Go API and CLI,
with bounded JSON input and atomic event publication.

Rename, confirmation/dry-run, and machine-readable inspection remain
unimplemented and are not advertised capabilities.

Exit criteria: every advertised CLI command performs a real, tested operation.

## Milestone 7: Security and operational safeguards

Dependencies: Milestones 1, 3, and 6.

- Define a symlink policy and enforce project-root containment.
- Add file, event, log, import, and replay resource limits.
- Harden permissions and temporary files.
- Document external side effects and replay idempotency requirements.

Initial implementation: event keys are bounded at 64 KiB, event records at
4 MiB, and replay has a bounded fuzz smoke test in CI. Filesystem boundary,
import, log-size, and replay-budget controls remain.

Exit criteria: filesystem boundary and resource exhaustion behavior are
explicitly tested and documented.

## Milestone 8: Release engineering

Dependencies: all previous milestones.

- Add fast pull-request CI and scheduled extended tests/fuzzing.
- Add realistic benchmarks and record actual results.
- Complete architecture, storage, determinism, branching, recovery, security,
  API, compatibility, and performance documentation.
- Decide licensing; do not invent a license.
- Add changelog, reproducible builds, version reporting, checksums, and a
  supported OS/architecture matrix.

Exit criteria: release checklist is evidence-backed and all remaining
limitations are explicit.
