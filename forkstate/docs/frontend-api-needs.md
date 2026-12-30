# Frontend API needs

This records the backend gaps found during the Phase 0 UI plan. It is a
contract checklist, not an implementation claim.

## Existing endpoints

| Endpoint | Existing behavior | Frontend integration notes |
|---|---|---|
| `GET /v1/payments/{id}` | Returns `{ payment, history_hash, warning? }` | Summary available; align status names and expose a verified evidence summary for the release answer. |
| `GET /v1/payments/{id}/timeline` | Returns `{ payment_id, history_hash, events[] }`; events include schema version, sequence, recorded time, type and payload. | No per-event hash, gap explanation, or explicit `ResponseCode`/`ResultCode` split yet. |
| `POST /v1/payments/{id}/resolve` | Accepts `{ decision, reason, evidence_ref? }`; actor comes from authenticated principal. | Supports append-only resolution, but UI needs a safe way to show authenticated actor and outcome confirmation. |

## Missing endpoints or contract extensions

| Required endpoint | Current gap / suggested response |
|---|---|
| `GET /v1/payments?status=&q=&from=&to=&cursor=` | Not implemented. Add filtered list, masked MSISDN, age/created time, checkout/receipt/order refs, cursor and total/next-cursor metadata. Accept comma-separated status values for the “Stuck > 10 min” quick filter, and accept ISO dates or timestamps for `from`/`to`. |
| `GET /v1/review-queue` | Not implemented. Return oldest-first review items with reason, current status, age and payment ID. |
| `POST /v1/reconciliations` | Not implemented. Accept `multipart/form-data` CSV and mapping/tolerance fields; return reconciliation ID and initial status. |
| `GET /v1/reconciliations/{id}` | Not implemented. Return the five requested buckets plus ambiguous matches and settlement notes; support CSV/JSON export or provide export links. |
| `GET /v1/replay/verify?day=YYYY-MM-DD` | Not implemented. Return each payment's current/replayed state hash, match boolean, and divergent IDs/details. |
| `GET /v1/health` | Not implemented. Return poller state/last run, last callback received, shared token cache age, inbox/review queue depth, and stuck/unknown counts. Do not expose token contents. |
| `GET /v1/config/result-codes` | Not implemented. Return code, classification, source, verified flag, and config version read-only. |
| `GET /v1/session` (suggested) | Not implemented. Return the authenticated operator principal for display in the resolve confirmation. Do not return credentials or token data. |

## Existing-route contract extensions

- **Timeline event integrity:** include a per-event hash or chain verification
  result and a stable `history_hash`. State whether `payload` is redacted;
  never return raw callback bytes or secrets.
- **Callback description:** persist and return the sanitized callback
  `ResultDesc`; the current callback processor does not copy this field into
  `CallbackReceived`, so the UI cannot yet show the raw code and description
  together for every callback.
- **Verification details:** expose query `ResponseCode` separately from
  payment `ResultCode`, along with query time, configured classification,
  classification provenance, and query outcome. The query response's
  `ResponseCode` is not payment success.
- **Release decision:** include a server-computed evidence summary, e.g.
  `confirmed_by: query|statement`, and receipt-pending status. The UI may
  render the policy but must not infer proof from a callback.
- **Resolution:** preserve authenticated actor derivation. Confirm an outcome
  (`confirm`, `fail`, `needs_review`) plus mandatory reason and optional
  evidence reference; return the appended event and updated summary. Actor
  should not be trusted from arbitrary browser input.
- **Errors:** standardize JSON errors to include `error`, stable `requestId`,
  and optionally field errors. Existing handler responses currently omit
  `requestId`.
- **Authentication:** define bearer-token extraction/validation in the
  embedding application's authenticator. Return 401 consistently; UI keeps
  bearer material only in memory.
- **Unknown/final status mapping:** make result-code 1032 available in the
  relevant verification/event details so the UI can render “Cancelled by
  user” distinctly from other verified failures. Unknown codes remain
  visibly unverified.
- **Payment-list status filters:** support `cancelled_by_user` as a derived
  filter (failed with verified ResultCode `1032`), and comma-separated states
  for combined quick filters. The UI never maps an unverified result to
  “Failed”.

All list/detail/reconciliation payloads must return masked MSISDNs only.
Never include consumer secrets, passkeys, bearer tokens, or retained raw
callback bodies.
