# Payguard M-Pesa Reliability Layer Plan

Status: **Phase 0 complete; Phase 1 implemented; Phase 2 in progress.**

Working name: **payguard**. The project is currently the FORKSTATE Go module in
`forkstate/` inside the `lampdev-hardened` repository. This plan covers that
module, not the unrelated LAMP infrastructure at the repository root.

## Executive recommendation

Build a payment-specific, append-only event model on top of FORKSTATE's local
durable-log mechanisms, rather than representing money as integer-map keys or
using a branch per payment. Keep each payment's ordered event stream as the
authoritative record. Rebuild a small lookup projection from those streams at
startup; initially support one active service process per data directory and
coordinate writes so cross-payment identifier uniqueness is serialized. Do not
add SQLite until multi-process/multi-replica operation is a requirement and
its recovery/consistency contract is designed.

This layout gives each payment an independently replayable timeline and avoids
a single daily file becoming a hot, ever-growing write lock. It also makes
per-payment durability and audit inspection direct. The cost is that searches
by provider IDs, receipt, idempotency key, or order reference need an index.
That index is derived and rebuildable: a missing, stale, or corrupt index must
never override event history.

This design can guarantee at-most-once **ledger confirmation** when its
invariants hold. It cannot promise exactly-once external side effects or that
Daraja will always deliver callbacks. An ambiguous network result after an
STK request must remain unknown until verified or reconciled; do not retry an
ambiguous request in a way that could issue another prompt.

## Repository audit

The module is pre-1.0 and currently has one direct dependency,
`golang.org/x/sys` (used for Linux file locking and no-replace rename). The
Go standard library already supplies HTTP, JSON, CSV, cryptography, and
concurrency primitives needed for the planned MVP.

The durable reference model is still `map[string]int64` plus `set`, `add`, and
`subtract` events. `forkstate.Replay` supports generic application types only
in memory; the durable public `Project` and `Branch` API, storage codec,
snapshots, hashes, CLI, and examples are tied to the integer-map model.

The store already uses one JSONL stream per branch, strict event decoding,
contiguous sequence numbers, a stable sidecar `flock`, newline commit markers,
`fsync`, incomplete-tail recovery, atomic replacement, and a persisted
`.sha256` history-hash sidecar. It reloads the full stream for append/read
operations. The snapshot package validates state and history hashes but
serializes the integer-map state.

The current example data in `orders/.forkstate/` is generic balance/stock
history, not payment data. The existing docs also disagree about persisted
history hashes: `durability.md` describes the sidecar, while
`determinism.md` and `storage-format.md` still describe it as unpersisted or
planned. Phase 6 must reconcile those statements while preserving the generic
material as legacy documentation.

Baseline checks, run from `forkstate/`, passed:

```text
go test -race -count=1 ./...
go vet ./...
go build ./...
```

## Reuse and change map

| Existing component | Reuse decision | Payment-specific work |
|---|---|---|
| `internal/store` | Reuse its locking, append, durability, recovery, and atomic publication mechanisms. | Generalize the persisted record from the fixed integer `engine.Event`; support strict, versioned payment event records and test format migration/compatibility. Establish a payment-level stream identity and sequence. |
| `internal/engine` | Reuse the deterministic replay/hash principles and error discipline. | Replace integer-map transitions with a payment aggregate reducer. Canonically hash the versioned payment event envelope and resulting aggregate; keep history and state hashes distinct. |
| `internal/snapshot` | Reuse atomic checkpoint publication and validate-before-use pattern if replay size requires snapshots. | Adapt snapshots to payment aggregate/projection versions. Do not snapshot before measuring replay needs; event streams remain authoritative. |
| File locking in `store` / `branch` | Reuse for single-stream append serialization. | Add a coordinator for cross-payment idempotency and uniqueness checks, plus an exclusive data-directory service lock for the initial single-writer deployment model. |
| `internal/branch` | Keep as a secondary what-if feature only. | Do not model each payment as a branch. If retained, use it only to replay a day under changed polling/rule policy and compare outcomes. |
| Public Go API (`api.go`) | Reuse Go package conventions and generic replay as an optional utility. | Expose payment-oriented creation, lookup, timeline, resolve, and reconciliation operations. Do not expose integer-map state as the payment API. |
| `cmd/forkstate` | Reuse CLI structure and tested command-dispatch patterns. | Rename/replace user-facing commands with `payguard`; retain only secondary branch commands if they remain useful. |
| Current generic docs/examples | Preserve as legacy material as requested. | Add payment docs, failure-mode coverage, and a simulator; mark old generic-state/banking docs as legacy rather than deleting them. |

No dependency is needed for an HTTP server/client, JSONL records, callback
parsing, CSV import, simulator, hashing, or initial in-memory indexing. If a
persistent SQLite index is later selected, choose and justify its driver then;
do not make that dependency decision implicitly during domain-model work.

## Proposed event and aggregate boundaries

Use an explicit payment aggregate, not a balance map. Each append-only event
must carry a schema version and stable payment identity, with deterministic
replay independent of wall-clock reads or network calls. Record decision
inputs/results as events; perform Daraja calls, HTTP delivery, and other
effects outside the reducer.

The planned vocabulary is the requested set:

- `PaymentIntentCreated`
- `StkPushRequested`, `StkPushAccepted`
- `CallbackReceived`
- `VerificationRequested`, `VerificationResult`
- `PaymentConfirmed`, `PaymentFailed`, `PaymentMarkedUnknown`
- `ReconciliationMatched`, `ReconciliationMismatch`
- `ManualResolution`

The aggregate must reject illegal transitions. A callback is evidence to
trigger verification, never sufficient proof of success. Confirmation is
allowed only after a trusted successful verification result or a matched
statement line. Checkout IDs and receipt numbers are unique; a payment is
confirmed at most once. A second STK request for an order is blocked until the
first attempt reaches a final state. Unknown after the configured verification
window transitions to `NeedsReview`, not automatic failure.

Result-code interpretation belongs in a validated, versioned configuration
table with provenance. The supplied reference pack is explicitly unofficial;
do not portray its code descriptions as Safaricom-confirmed. The requested
`1037 -> unknown, verify` behavior must be represented by configuration, not
embedded in reducer logic. Unknown or absent classifications fail closed to
verification/review; no result-code table should be invented from memory.

## Storage layout decision

### Selected for the initial plan: per-payment streams plus a rebuildable index

Store one ordered event stream per payment. Persist the intent and idempotency
mapping before attempting the external STK request. Persist the returned
`MerchantRequestID`/`CheckoutRequestID` immediately after the response. The
merchant's own payment ID is available before the request; the provider's
`CheckoutRequestID` is not known until a response arrives, so it cannot
honestly be stored before the call. If the call times out before a response,
preserve the attempt as ambiguous/unknown and do not blindly issue a second
prompt.

Build an in-memory index at startup from the event streams for:

- merchant idempotency key and order reference;
- `MerchantRequestID` and `CheckoutRequestID`;
- M-Pesa receipt number.

All index entries are projections of committed events, never the source of
truth. Rebuild after an unclean shutdown and fail startup on conflicting
identifiers rather than picking a winner. In the initial deployment, only one
payguard process may own a data directory; a directory-level lock and a
cross-stream write coordinator must serialize operations that enforce
uniqueness. This is necessary because per-file locks alone cannot atomically
enforce uniqueness across different payments.

If multiple service processes or replicas must share a data directory, pause
before enabling that deployment model. A SQLite index may make lookup and
uniqueness coordination practical, but event append and SQLite commit are not
one atomic transaction. Recovery must rebuild from event streams, and a
single-writer/coordination rule is still required. SQLite would remain a
rebuildable index, not the ledger.

### Why not one daily event log

A daily log makes cross-payment ordering and identifier checks simpler, and
can support replay-by-day directly. However, it centralizes writes under one
lock, grows without bound during the day, and the current append path reloads
the full stream. It also couples a payment timeline across date partitions and
requires explicit timezone/partition semantics. Choose it only if global
ordering or day-level replay is more important than per-payment isolation and
the store is redesigned for bounded/indexed append.

## Intake, privacy, and external-effect boundaries

The callback endpoint must durably accept an intake record before returning a
success acknowledgment and must not redirect. Callback processing is
asynchronous and idempotent. There is a design detail to settle before Phase 2:
the stated HTTP requirement says persist the raw payload first, while the
domain event list calls for a raw-payload hash plus parsed fields and the
privacy constraint forbids retaining an unprotected MSISDN. The proposed
boundary is a tightly permissioned, encrypted durable inbox for raw bytes,
followed by a `CallbackReceived` event containing the payload hash and
minimum parsed fields; remove inbox bytes only after that event is durable.
Confirm retention, encryption-key handling, and whether inbox contents are
retained for audit or only until processing.

Mask MSISDN in every log and ordinary event. If stable comparison is needed,
use a keyed HMAC with a secret supplied through the environment rather than a
plain hash vulnerable to phone-number enumeration. Any raw callback/request
payload that includes a phone number needs encryption and a documented
retention policy. Daraja credentials/passkey and webhook path secrets are
environment-provided and never committed.

Intent-before-call and result-after-call cannot provide a distributed
transaction with Daraja. A crash or timeout between sending the request and
persisting the response can leave a real prompt without a local Checkout ID.
No provider idempotency guarantee is established by the supplied materials.
Represent this as uncertainty, query only when a reliable provider identifier
is available, and resolve through later statement evidence/manual review as
appropriate. Likewise, a local confirmed event cannot by itself guarantee an
exactly-once credit in a merchant's separate database. Merchant integration
must use an idempotent confirmation key or poll the durable payment state;
do not describe arbitrary downstream side effects as exactly-once.

Neutral callback paths, per-deployment secret path token, optional operator
configured IP allowlist, immediate acknowledgment, and no redirects are
requirements. An IP allowlist is not callback authentication. The callback
remains an untrusted hint even when delivered over HTTPS or from an allowed
address.

## External Daraja evidence and assumptions

The supplied Daraja reference pack labels itself **unofficial** and reports
that the official detail pages could not be read. The attached Postman
collection contains example STK Push, STK Push Query, Transaction Status, C2B,
and OAuth request shapes, but its request examples have no response fixtures
and do not settle current production behavior. Treat both as leads, not
confirmed guarantees.

In particular, confirm from the official pages the exact request/response
schemas, OAuth token lifetime/rate limits, callback delivery/retry rules,
callback authentication, amount and timestamp semantics, query result
classification, how to resolve a lost STK response, statement/pull coverage,
and any Daraja 3.0 changes. Do not claim a sandbox observation proves
production behavior. Mark each integration behavior as official, observed in
sandbox, or modeled in Phase 6 documentation.

## Phase gates and planned verification

1. **Phase 0 — audit and plan: complete.**
2. **Phase 1 — domain model: complete.** Typed versioned events, deterministic
   reducer, configurable result-code classifications, and invariant tests
   are implemented. Unknown classifications fail closed.
3. **Phase 2 — intake, verify, poll: in progress.** Durable per-payment
   JSONL, rebuildable indexes, encrypted callback inbox, neutral token-path
   callback handler, asynchronous processor, provider interface, simulator,
   bounded polling/backoff, and authenticated REST/Go APIs are implemented.
   The production Daraja adapter remains deferred until official request,
   response, query, and callback-acknowledgment documentation is supplied.
   Callback parsing follows the user-provided unofficial sample shape and is
   not a claim of production compatibility.
4. **Phase 3 — reconciliation: complete.** Configurable CSV column/date
   mapping, receipt-first matching, amount/time/reference fallback, duplicate,
   mismatch, ambiguity, orphan, and settlement-note reports in CSV and JSON
   are implemented. A successful statement match can confirm a payment only
   after a statement evidence event is durably appended; a statement-only
   confirmation may have no receipt number when the configured reference,
   amount, and timestamp match uniquely. Statement rows use whole-KSh amounts;
   observed settlement dates produce calendar-day T+N notes. No provider
   statement schema or bank settlement schedule is assumed.
5. **Phase 4 — simulator and tests: complete.** The deterministic simulator
   emits duplicate/delayed/out-of-order/spoofed callbacks, missing-callback
   query recovery, 1037-then-success query sequences, and ambiguous request
   timeouts. Named failure-mode tests cover each path; a fuzz test checks
   order/duplicate-invariant business state, and repository tests cover
   replay hashes plus concurrent duplicate callbacks under the race detector.
6. **Phase 5 — CLI and replay: complete.** The `payguard` CLI provides the
   seven-mode deterministic demo, payment timeline, day replay/hash
   verification, statement reconciliation, and pending-payment doctor. It
   requires `PAYGUARD_DATA_DIR` and `PAYGUARD_RESULT_CODES` for persistent
   commands. Branch replay remains secondary; no UI is implemented.
7. **Phase 6 — docs: complete.** The README describes Payguard, with the
   deterministic demo as the primary quick start. Failure-mode and
   observed-vs-modeled docs separate modeled behavior from evidence.
   Storage/durability/determinism docs distinguish the payment format from
   the legacy generic integer-map runtime.

Before each phase commit, run the requested `go build ./...`, `go vet ./...`,
and `go test -race ./...` from `forkstate/`, plus phase-specific tests. Keep
each phase reviewable and do not commit credentials.

The final demo script must run all seven simulator failure modes and print
each payment timeline, final state, and replay-equality proof/hash.

### Implemented Phase 2 boundary

`internal/payment` now persists one versioned JSONL stream per payment through
the shared store durability mechanisms. Startup replays streams and rebuilds
identifier indexes; one process owns a data directory at a time. Callback
bodies are AES-GCM encrypted in a restricted inbox, then removed only after a
sanitized callback event and its history sidecar are durable. The callback
handler returns an empty HTTP 200 after inbox persistence; this generic
acknowledgment is modeled, not confirmed as the response Daraja requires.

The payment API requires an embedding-application authenticator. The resolved
principal is recorded as the manual-resolution actor; authentication itself
is intentionally outside this package. The polling and provider interfaces
are operational with the deterministic simulator, but production OAuth/STK
wire behavior remains blocked on official documentation.

## Decisions and remaining open questions

1. **Deployment concurrency — resolved:** one active payguard process per
   data directory is the initial target. Revisit only before enabling
   multi-process deployments.
2. **Raw callback retention — resolved:** AES-GCM encrypt the durable inbox
   payload with an operator-provided 32-byte key and delete it after the
   corresponding sanitized event is durably appended.
3. **Official reference material — implementation policy resolved:**
   defer production Daraja behavior until official pages and the M-Pesa
   Express detail page are supplied. Official-first pack v2 is now integrated
   behind the interface; production credentials, callback IP re-check, and
   real sandbox production fixtures remain required before go-live.
4. **Ambiguous STK response — initial policy set:** do not automatically
   repeat an STK call after a potentially transmitted request. Keep the
   payment unknown; without a CheckoutRequestID, move it to `NeedsReview` at
   the configured final window. Revisit only if official docs establish a
   safe recovery path.
5. **Result-code config — resolved:** no production code table ships in the
   package. Operators supply a provenance-bearing table; unlisted and
   unverified codes classify as unknown and are verified/reviewed.
6. **Confirmation delivery — initial policy set:** merchants poll the
   authenticated payment GET endpoint and should process the stable payment
   ID idempotently. No outbound webhook/outbox contract is included yet.
7. **Reconciliation source — initial policy set:** CSV statements are first;
   defer Pull Transactions until official coverage and paging behavior are
   confirmed.
8. **Manual-resolution identity — resolved:** the embedding application must
   authenticate API requests and provide the actor principal. This package
   does not provide user authentication.
9. **Compatibility and release identity — open:** generic FORKSTATE APIs and
   docs remain in place as legacy material; the module path remains
   `github.com/Movineo/forkstate` until a separate rename decision.

**Phase gate:** the Phase 0 review gate was cleared by the user's instruction
to proceed. Phase 1 is complete and Phase 2 is underway. No production Daraja
behavior is assumed from the unofficial reference pack; later phases remain
gated on their listed evidence and validation requirements.
