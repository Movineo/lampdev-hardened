# Payguard

**An M-Pesa payment reliability layer for Kenyan developers.**

Payguard builds a replayable payment audit trail for Safaricom Daraja STK Push
payments. It prevents callback-only confirmation, deduplicates callbacks and
receipts, preserves ambiguous provider outcomes for verification, and provides
receipt-first reconciliation with statement CSV imports.

The implementation is built on the FORKSTATE event-runtime foundations:
durable JSONL, ordered replay, SHA-256 state/history hashes, file locking,
snapshots, and optional branch replay. Those generic facilities remain in this
repository as a legacy/runtime foundation; the payment API is payment-specific.

## Payment model

```text
PaymentIntentCreated
  -> StkPushRequested
  -> StkPushAccepted
  -> CallbackReceived / VerificationRequested
  -> VerificationResult
  -> PaymentConfirmed or PaymentFailed or NeedsReview
```

## Current capabilities

- Typed, versioned payment events and deterministic replay.
- Per-payment JSONL streams with rebuildable in-memory indexes.
- Sidecar SHA-256 history verification and state hashes.
- Idempotency by payment key, CheckoutRequestID, and receipt.
- Callback intake through a neutral secret-token path.
- AES-GCM encrypted temporary callback inbox with delete-after-durable-event.
- Callback metadata is untrusted until verification or statement reconciliation.
- Configurable result-code table; unknown/unverified codes fail closed.
- STK Push Query abstraction and deterministic provider simulator.
- Exponential polling with a hard final review window.
- Authenticated REST and mirrored Go service APIs.
- Receipt-first and amount/time/reference CSV reconciliation.
- JSON and CSV reconciliation reports.
- `payguard` timeline, replay, reconcile, doctor, and demo commands.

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

Build the CLIs:

```bash
go build -o forkstate ./cmd/forkstate
go build -o payguard ./cmd/payguard
```

## Quick start

Run the acceptance simulator:

```bash
./payguard demo
```

Persistent commands need a data directory and an operator-supplied result-code
table:

```bash
export PAYGUARD_DATA_DIR=/var/lib/payguard
export PAYGUARD_RESULT_CODES=/etc/payguard/result-codes.json

./payguard payment timeline <payment-id>
./payguard replay --day 2026-12-29
./payguard reconcile --statement statement.csv \
  --amount-column Amount \
  --timestamp-column Date \
  --time-layout '2006-01-02 15:04:05'
./payguard doctor --pending-for 15m
```

## Branch support

Fork: `./forkstate branch fork my-project main experiment`

Historical fork: `./forkstate branch fork my-project main experiment --at 2`

Promote: `./forkstate branch promote my-project main experiment`

Branch support remains secondary. It is only intended for replaying a day
under alternative polling/reconciliation rules and diffing outcomes.

## Legacy generic runtime demonstrations

- [Banking execution experiment](examples/banking/README.md)
- [Custom application state replay](examples/custom-state/README.md)
- [SACCO loan-rate scenario demo](examples/sacco-scenarios/README.md)

## Security and honesty boundaries

- A callback alone never confirms money.
- Unverified and unknown provider result codes never become confirmed success.
- Unknown STK outcomes are not auto-failed.
- Raw MSISDN values are masked or keyed-HMAC hashed in payment events.
- Production Daraja behavior is not claimed until official documentation is
  supplied and the real HTTP/OAuth adapter is validated.
- Payguard prevents double-ledger confirmation but cannot make a separate
  merchant database transaction exactly-once.
- Callback source IP allowlists are not callback signing/authentication.

## Engineering status

FORKSTATE is currently pre-1.0. The implemented local-filesystem guarantees,
known limitations, and release blockers are recorded in:

- [Payguard implementation plan](docs/mpesa-plan.md)
- [Failure modes](docs/failure-modes.md)
- [Observed vs modeled behavior](docs/observed-vs-modeled.md)
- [Legacy engineering readiness audit](docs/engineering-readiness-audit.md)
- [Implementation roadmap](docs/implementation-roadmap.md)
- [Storage format](docs/storage-format.md)
- [Durability and recovery](docs/durability.md)
- [Determinism](docs/determinism.md)
- [Security status](docs/security.md)
- [Go API reference](docs/api-reference.md)
- [Branch lifecycle](docs/branching.md)
- [Compatibility and transfer](docs/compatibility.md)
- [Performance](docs/performance.md)
- [Deployment and release gates](docs/deployment.md)
