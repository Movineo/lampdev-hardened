# Daraja behavior: observed, official, and modeled

This document separates evidence from implementation assumptions. It is not a
claim of official Safaricom behavior.

## Official Daraja documentation

No official Safaricom portal detail page or official Daraja response fixture is
checked into this repository. Until those are supplied and saved under
`docs/daraja/`, production behavior must remain open.

Official portal pages to capture:

- Getting Started
- Authorization
- M-Pesa Express
- Customer To Business
- Transaction Status
- Pull Transactions
- Bill Manager

Daraja 3.0 changes are explicitly not modeled as confirmed behavior.

The official-first M-Pesa Express reference pack v2 is now integrated in
policy:

- OAuth, STK Push, STK Push Query, and callback field shapes are implemented
  behind interfaces.
- The real HTTP client is available in `internal/payment/daraja.go`.
- Only result codes 0 and 1032 are in the official verified table.
- STK success from a query may set `confirmed_receipt_pending`; later callback
  or statement evidence may supply the receipt.
- The supplied callback IP list is the default allowlist but remains
  re-verifiable before go-live.
- Production credentials and endpoints remain environment-configured.

## Observed in tests/sandbox only

The repository does not include a recorded real or sandbox success callback.
The supplied Postman collection is request-oriented and has no response
fixture that is treated as a production baseline.

The simulator's success, 1037, duplicate, delayed, missing, out-of-order,
spoofed, and timeout scenarios are synthetic tests. Passing them demonstrates
local code behavior only.

## User-provided unofficial reference material

The supplied reference pack reports:

- STK Push and STK Query request/response field names.
- Numeric/string `ResultCode` representations.
- Callback metadata item name/value structure.
- 1037 as unknown/timeout in one practitioner interpretation.
- Possible callback duplication, missing callbacks, redirects, and slow
  acknowledgment behavior.
- Daraja as having no callback signing in a practitioner source.

These entries are not treated as official. 1037 is configurable and test-only
because the official code table has not been supplied. Missing official
behaviors include callback signing, retry rules, acknowledgment deadline,
OAuth lifetime/rate limits, lost-request recovery, and Pull Transactions/STK
coverage.

## Modeled safety policy

The implementation deliberately uses fail-closed behavior:

- Callback is evidence, never payment proof.
- Confirmation requires successful query evidence or matching statement evidence.
- Missing and unverified result codes become `unknown_verify`.
- Unknown remains unknown until the configured review window.
- Unknown after the window becomes `NeedsReview`, never `Failed`.
- Callback receipt, amount, and payer metadata cannot credit a payment alone.
- An ambiguous network request is not retried into a second prompt.
- A checkout or receipt lookup uniquely identifies at most one payment.

These are product policies, not claims about how Daraja behaves.
