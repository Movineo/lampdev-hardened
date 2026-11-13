# FORKSTATE Engineering Readiness Audit

Date: 2026-11-13

## Executive summary

FORKSTATE is a deterministic integer-map state-machine runtime with ordered
JSONL event histories, branch lineage, durable snapshots, persisted history
integrity metadata, a public Go API, and a CLI. The implementation is
well-suited to controlled local Linux use and has race-tested unit coverage.
It remains pre-1.0 because crash/power-loss evidence, filesystem boundary
hardening, resource budgets, licensing, and release artifacts are incomplete.

## Implemented and tested

- Deterministic replay with contiguous sequences and checked arithmetic.
- Canonical state hashes and ordered SHA-256 history hash chains.
- Strict event decoding, bounded keys/records, and incomplete-tail recovery.
- Canonical symlink-aware log identity and stable `flock` sidecar locks.
- Synced append and atomic replacement with directory synchronization.
- Explicit persisted-history verification; legacy logs remain readable.
- Durable validated snapshots with state/history checks and replay fallback.
- Branch creation, historical forks, comparison, conservative promotion,
  archive, safe leaf deletion, bounded export, and import.
- Exported Go API for project, branch, snapshot, integrity, lifecycle, and
  transfer operations.
- CLI support for state, history, lifecycle, and transfer operations.
- CI race tests, vet/build/format checks, fuzz smoke coverage, and replay
  benchmarks for 1K, 10K, and 100K events.

The standard verification commands are:

```text
go test -race -count=1 ./...
go vet ./...
go build ./...
gofmt -l .
git diff --check
bash -n examples/banking/run.sh
```

## Unverified or unsupported

- There is no power-loss or crash harness; sync and replacement failures are
  covered through injection, not physical interruption.
- Support is limited to tested local Linux filesystems. Network filesystems
  and non-Linux platforms are not claimed.
- Project-root symlink replacement races and full filesystem containment are
  not hardened against adversarial concurrent mutation.
- Replay/log byte, count, and time budgets are not yet configurable.
- Metadata is not authenticated independently of the event history.
- The public API intentionally supports only the integer-map reference engine;
  generic application-defined state machines are out of scope.
- CLI exit codes are currently generic and inspection output is human-readable.
- Branch rename, confirmation, dry-run, and machine-readable inspection are
  not implemented.

## Release blockers

Before calling this v1.0, the project still needs an explicit license,
versioning and changelog policy, reproducible release builds/checksums, a
supported OS/architecture matrix, and documented crash-recovery evidence.
Filesystem security policy and operational resource limits should either be
implemented or explicitly accepted as out-of-scope release constraints.

## Current release posture

Status: **pre-1.0 / controlled local use**.

The implemented guarantees and limitations are documented in the
[storage format](storage-format.md), [durability and recovery](durability.md),
[security status](security.md), [compatibility and transfer](compatibility.md),
and [performance](performance.md) documents.
