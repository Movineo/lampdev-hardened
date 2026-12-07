# FORKSTATE Engineering Readiness Audit

Date: 2026-12-07

## Executive summary

FORKSTATE is a deterministic integer-map state-machine runtime with ordered
JSONL event histories, branch lineage, durable snapshots, persisted history
integrity metadata, a public Go API, and a CLI. The implementation is
well-suited to controlled local Linux use and has race-tested unit coverage.
It remains pre-1.0 because crash/power-loss evidence, filesystem boundary
hardening, resource budgets, licensing, and release artifacts are incomplete.

## Commercial assessment

This is meaningful technical work with a plausible commercial foundation, not
a toy project. The strongest product thesis is a deterministic branching and
replay engine for teams building simulations, workflow decision systems,
financial scenario analysis, policy testing, or other stateful applications
where explaining and comparing alternative histories has direct economic
value.

The current repository is still a runtime component and reference engine, not
yet a commercial product. Durable branching remains integer-map based; the
generic application-state API is in-memory replay only. The local-filesystem
deployment model, Linux-only evidence, and lack of operational controls mean
that a buyer cannot yet adopt it as a dependable platform for arbitrary
production workloads. More storage features alone will not close that gap.

An example now demonstrates a SACCO loan-rate versus dividend scenario using
synthetic data. It is a product hypothesis demonstrator, not a financial
analysis service: the assumptions are unvalidated and there is no SACCO data
import, accounting sign-off, or regulatory model.

Commercial viability depends on proving one narrow use case end to end:

1. Select a design partner problem with expensive state transitions and a
   measurable need for branching, replay, auditability, or what-if analysis.
2. Provide an application-defined state-machine API and a production
   deployment model, rather than requiring customers to fit integer maps.
3. Demonstrate crash recovery, upgrade compatibility, security boundaries,
   observability, backups, and performance under a representative workload.
4. Package a supported release with licensing, versioning, documentation,
   examples, and a support/compatibility policy.
5. Validate willingness to pay before expanding into a general-purpose
   execution platform.

The project should be treated as a promising infrastructure core at
pre-product-market-fit, not marketed as v1.0 or a general database yet.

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
- A deterministic synthetic SACCO scenario demo with configurable rate and
  dividend assumptions and an HTML comparison report; the report explicitly
  states its limitations and makes no regulatory claims.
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
- Generic application-defined replay is available, but generic durable
  branching/storage is not yet part of the stable API.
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
