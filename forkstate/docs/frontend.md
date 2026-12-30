# Payguard operations console — frontend plan

**Status: Phases 1 and 2 complete.** The shell, in-memory API authentication,
theme controls, typed API client, fixture-backed Vite API, Payments list, and
payment-detail workflow are implemented. Later operations screens, UI tests,
and Go embedding remain for their planned phases.

## Product boundary

This is an operations console for developers and finance staff, not a checkout
or marketing site. Its primary task is to answer whether it is safe to release
goods, explain payment uncertainty from the append-only event history, and
compare the ledger with a M-Pesa statement.

The UI is read-only except for appending a manual-resolution event and
submitting a reconciliation. It has no event edit/delete controls.

## Current backend audit

The Go module currently provides:

- `GET /v1/payments/{id}` — payment view, history hash, and optional warning.
- `GET /v1/payments/{id}/timeline` — events with schema version, sequence,
  recorded time, type, payload, and history hash.
- `POST /v1/payments/{id}/resolve` — accepts `decision`, `reason`, and
  optional `evidence_ref`. The authenticated principal is recorded as actor.

The REST handler already uses an embedding-application authenticator and
returns 401 when authentication fails. It does not define bearer-token
validation itself. Error bodies currently contain `error` only, without a
stable `requestId`.

The other UI API routes below are not implemented. The Go package also does
not currently expose event-level hash values, query `ResponseCode`, poller
health, or an authenticated operator identity endpoint. These gaps are listed
explicitly in [frontend-api-needs.md](frontend-api-needs.md) for the API phase.

## Proposed component tree

```text
PayguardApp
├── ThemeProvider
├── ApiProvider
│   ├── AuthGate
│   │   ├── LockedScreen
│   │   └── OperationsShell
│   │       ├── SkipLink
│   │       ├── SideNavigation
│   │       ├── TopBar
│   │       │   ├── ConnectionStatus
│   │       │   ├── AutoRefreshControl
│   │       │   └── ThemeControl
│   │       └── RouteView
│   │           ├── PaymentsPage
│   │           │   ├── PaymentFilters
│   │           │   ├── QuickFilters
│   │           │   └── PaymentsTable
│   │           ├── PaymentDetailPage
│   │           │   ├── SummaryPanel
│   │           │   ├── ReleaseAnswer
│   │           │   ├── PaymentTimeline
│   │           │   │   ├── TimelineView
│   │           │   │   └── CompactEventTable
│   │           │   ├── VerificationPanel
│   │           │   ├── IntegrityPanel
│   │           │   └── ResolveDialog
│   │           ├── ReviewQueuePage
│   │           ├── ReconciliationPage
│   │           │   ├── StatementDropzone
│   │           │   ├── ColumnMapper
│   │           │   └── ReconciliationBuckets
│   │           ├── ReplayPage
│   │           ├── HealthPage
│   │           └── ResultCodeConfigPage
│   └── Shared
│       ├── PaymentStatePill
│       ├── ResultCodeBadge
│       ├── CopyButton
│       ├── RequestError
│       ├── LoadingSkeleton
│       ├── EmptyState
│       └── ConfirmDialog
└── ToastRegion
```

Shared components must preserve keyboard operation, visible focus, text labels
alongside icons/colors, and reduced-motion preferences. Table rows are
keyboard-focusable links/buttons rather than click-only containers. Payload
views use a redaction pass before rendering or copying.

## Routes

All routes are mounted below `/ui`. Search and date filters are encoded in
the URL; theme is the only persisted browser preference.

| Route | Screen |
|---|---|
| `/ui/payments` | Payment list, filters, quick filters, cursor paging |
| `/ui/payments/:id` | Payment summary and release answer |
| `/ui/payments/:id?tab=history` | Redacted ordered event timeline or compact table |
| `/ui/payments/:id?tab=verification` | Verification attempts |
| `/ui/payments/:id?tab=integrity` | History-hash comparison and replay action |
| `/ui/payments/:id?tab=actions` | Append-only manual resolution |
| `/ui/review-queue` | Oldest Needs review payments first |
| `/ui/reconciliation` | CSV upload, mapping, results, exports |
| `/ui/replay` | Replay and verify by day |
| `/ui/health` | Poller, callbacks, shared token cache, queues and stuck counts |
| `/ui/config` | Read-only result-code classification table |

An authentication failure transitions to the locked state without exposing
stale protected data. The user can replace the bearer token in memory and
retry. No token is written to localStorage, sessionStorage, cookies, URLs, or
logs.

## Payment state presentation

The display has exactly the requested nine labels. Use an inline icon,
accessible text, and a distinct color for every pill. Result code 1032 refines
a failed payment to “Cancelled by user”; an unknown result or timeout stays
“Unknown (verify)”, never “Failed”. `verifying` is shown as “Unknown (verify)”
with a separate “Query in progress” sublabel.

| Display label | Current backend value / derivation | Visual and release treatment |
|---|---|---|
| Created | `intent_created` | Neutral document icon; not releasable |
| Prompt sent | `push_requested` | Blue outgoing-prompt icon; not releasable |
| Awaiting customer | `pending` | Amber clock icon; not releasable |
| Unknown (verify) | `unknown`, `verifying`, or ambiguous request | Violet question/refresh icon; wait and verify |
| Confirmed - receipt pending | `confirmed_receipt_pending` | Teal check-with-clock icon; query says paid, receipt not yet known; release answer is Yes with that caveat |
| Confirmed | `confirmed` | Green check icon; release only when supported by verification/statement evidence |
| Failed | `failed`, except verified ResultCode 1032 | Red stop icon; terminal verified failure |
| Cancelled by user | `failed` with verified ResultCode `1032` | Gray crossed-circle icon; terminal cancellation |
| Needs review | `needs_review` | Orange alert icon; operator action required |

The summary's release answer is independent of color: **Yes** for a confirmed
payment with verification or statement evidence, including “Confirmed -
receipt pending” when the query verified payment; **Wait** for
unknown/verifying states; **No** for all other states. The UI calls out
“Callback received” and “Verified by query” separately. A callback alone never
changes the release answer.

Only codes `0` and `1032` are officially documented in the supplied
portal-derived pack. Any other code displays an “Unverified classification”
badge with its configured source in a tooltip. The raw result code and
description remain visible in the event/verification views.

## Interaction and privacy rules

- Format amounts as `KES` with grouping and no forced decimal places. Honor
  actual fractional values if an API later supports them.
- Render event timestamps in `Africa/Nairobi` with 24-hour time; expose
  relative time on hover/focus and UTC in a tooltip.
- Never unmask an MSISDN. The UI only renders the API's masked value and does
  not attempt to reverse or normalize it.
- Redact keys matching token, secret, password, passkey, authorization, and
  raw MSISDN fields before JSON expansion or clipboard copy.
- Do not store payment data, filters, or credentials in browser storage.
  Filters may be in the URL; the theme preference may use one dedicated
  localStorage key.
- Auto-refresh every 30 seconds on the list and non-final detail, plus
  “Confirmed - receipt pending” while awaiting receipt evidence; pausable by
  the operator. Pause while any dialog is open and stop for terminal states.
- Errors show HTTP context and `requestId` when the API supplies one. A 401
  locks the console and clears the in-memory token.
- Use inline SVG icons and bundled system fonts; no remote fonts, analytics,
  or third-party runtime calls. All UI assets are local/offline.
- Target 360 px minimum width, WCAG AA contrast, focus-visible styling,
  semantic headings/landmarks, and reduced-motion support.

## API client and mock-server plan

Define one typed `PayguardApi` interface for payment list/detail/timeline,
resolution, review queue, reconciliation, replay verification, health, and
result-code configuration. The production implementation uses same-origin
`fetch` under `/v1` and adds the bearer token from in-memory auth state.
Normalize API errors to `{ message, requestId?, status }`.

The mock mode is a small Vite development-server middleware using local
fixtures, not a production mock endpoint. It implements authenticated list,
detail, timeline, session, replay, and resolution routes. A mock resolution
appends events to in-memory fixture history and updates that fixture's state;
it never edits or deletes history. The seven named failure-mode fixtures are
included. The mock server and fixtures contain no real customer data or
credentials. Other operations-screen mock routes are added in Phase 3.

## Vite, embedding, and dependencies

Proposed source directory: `web/`. Build static output to
`internal/ui/dist/`, where a Go package can embed its own `dist` directory
using `//go:embed dist`. Mount the embedded filesystem at `/ui/` and use the
SPA entrypoint for UI paths only; `/v1` and webhook routing remain separate.
CI must build the frontend before `go build ./...`; retain the generated
assets required for Go's embed compiler and keep the bundle within the
300 KB gzipped target.

No frontend dependencies are present in the Go module. Proposed npm
dependencies and one-line justifications:

| Dependency | Purpose |
|---|---|
| `react`, `react-dom` | UI rendering and accessible interactive components |
| `vite`, `@vitejs/plugin-react`, `typescript` | Strict TypeScript build and local development |
| `react-router-dom` | Typed/deep-linkable screen routes and history navigation |
| `@eslint/js` | ESLint's maintained recommended JavaScript rules |
| `vitest`, `jsdom` | Fast component/state tests in CI |
| `@testing-library/react`, `@testing-library/user-event`, `@testing-library/jest-dom` | User-observable component assertions and keyboard interaction tests |
| `@playwright/test` | End-to-end smoke tests across each required screen |
| `@axe-core/playwright` | Automated accessibility checks on every screen |
| `eslint`, `typescript-eslint`, `eslint-plugin-react-hooks`, `globals` | Type-aware linting and React hook correctness |
| `@types/react`, `@types/react-dom`, `@types/node` | Type declarations for React, DOM, and Vite config |

Use plain CSS variables and system fonts; no Tailwind or component library is
planned. No MSW dependency is planned because Vite middleware can serve the
small fixture API for both local demo and Playwright.

## Phase sequence

1. **Phase 0 — plan:** completed; see this document and
   [frontend-api-needs.md](frontend-api-needs.md).
2. **Phase 1 — shell, theme, API client, mock server, Payments list:** complete.
3. **Phase 2 — detail, event history, verification, integrity, resolution:** complete.
4. **Phase 3 — review queue, reconciliation, replay, health, config.**
5. **Phase 4 — component and Playwright tests, axe checks, bundle budget,
   `go:embed` integration, CI and docs.**

Each implementation phase gets a small commit. Before each phase commit run
frontend typecheck/lint/tests/build and Go build/vet/race tests. Phase 4 must
also run one Playwright smoke test per screen and axe on every screen.

## Running the Phase 2 demo

From `web/`, run `npm install` followed by `npm run dev` and open the printed
`/ui/` URL. Select **Open local demo** to use the Vite fixture API without a
backend. The bearer token entered for a live API connection remains only in
React memory; only the `payguard-theme` preference is stored in localStorage.
Open a payment to inspect its event history, verification attempts, integrity,
and append-only resolution flow. `npm run build` typechecks and writes static
assets to `internal/ui/dist/`; Go embedding is reserved for Phase 4.
