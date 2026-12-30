import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { ApiError, type Payment, type PaymentListFilters } from "../api";
import { PaymentStatePill, UnverifiedCodeBadge } from "../components/PaymentStatePill";
import { usePayguard } from "../App";

const statusOptions = [
  ["intent_created", "Created"],
  ["push_requested", "Prompt sent"],
  ["pending", "Awaiting customer"],
  ["unknown", "Unknown (verify)"],
  ["confirmed_receipt_pending", "Confirmed - receipt pending"],
  ["confirmed", "Confirmed"],
  ["failed", "Failed"],
  ["cancelled_by_user", "Cancelled by user"],
  ["needs_review", "Needs review"],
] as const;

function formatAmount(amount: number): string {
  return new Intl.NumberFormat("en-KE", {
    style: "currency",
    currency: "KES",
    currencyDisplay: "code",
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  }).format(amount);
}

function endOfNairobiDay(value: string): number | undefined {
  const timestamp = Date.parse(
    /^\d{4}-\d{2}-\d{2}$/.test(value)
      ? `${value}T23:59:59.999+03:00`
      : value,
  );
  return Number.isNaN(timestamp) ? undefined : timestamp;
}

function ageLabel(createdAt: string, now = Date.now()): string {
  const elapsed = Math.max(0, now - Date.parse(createdAt));
  const minutes = Math.floor(elapsed / 60_000);
  if (minutes < 1) return "Under 1 min";
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours}h ${minutes % 60}m`;
  const days = Math.floor(hours / 24);
  return `${days}d ${hours % 24}h`;
}

function useQueryFilters(
  queryString: string,
  now: number,
): { filters: PaymentListFilters; stuck: boolean } {
  return useMemo(() => {
    const searchParams = new URLSearchParams(queryString);
    const status = searchParams.get("status") ?? "";
    const stuck = searchParams.get("stuck") === "10";
    const filters: PaymentListFilters = {
      q: searchParams.get("q") ?? "",
      cursor: searchParams.get("cursor") ?? "",
    };
    const from = searchParams.get("from") ?? "";
    const to = searchParams.get("to") ?? "";
    if (from) filters.from = from;
    if (to) filters.to = to;
    if (stuck) {
      filters.status = "pending,push_requested,unknown,verifying";
      const threshold = now - 10 * 60_000;
      const existingTo = to ? endOfNairobiDay(to) : undefined;
      filters.to =
        existingTo === undefined
          ? new Date(threshold).toISOString()
          : new Date(Math.min(threshold, existingTo)).toISOString();
    } else if (status === "unknown") {
      filters.status = "unknown,verifying";
    } else if (status) {
      filters.status = status;
    }
    return { filters, stuck };
  }, [now, queryString]);
}

function ErrorPanel({ error, onRetry }: { error: Error; onRetry: () => void }) {
  return (
    <div className="request-error" role="alert">
      <div>
        <strong>Payments could not be loaded</strong>
        <p>{error.message}</p>
        {error instanceof ApiError && error.requestId && (
          <p className="request-id">Request ID: {error.requestId}</p>
        )}
      </div>
      <button className="button button-secondary" onClick={onRetry}>Try again</button>
    </div>
  );
}

function LoadingRows() {
  return (
    <div aria-label="Loading payments" className="table-scroll">
      <table className="payments-table">
        <thead>
          <tr>
            <th scope="col">Order reference</th>
            <th scope="col">Status</th>
            <th scope="col">Amount</th>
            <th scope="col">CheckoutRequestID</th>
            <th scope="col">Receipt</th>
            <th scope="col">Age</th>
          </tr>
        </thead>
        <tbody>
          {Array.from({ length: 6 }, (_, index) => (
            <tr aria-hidden="true" className="skeleton-row" key={index}>
              {Array.from({ length: 6 }, (_, cell) => (
                <td key={cell}><span className="skeleton" /></td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setCopyError(false);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      setCopyError(true);
    }
  }

  return (
    <button
      aria-label={`Copy ${label}`}
      className="copy-button"
      onClick={(event) => {
        event.stopPropagation();
        void copy();
      }}
      onKeyDown={(event) => event.stopPropagation()}
      onMouseDown={(event) => event.stopPropagation()}
      title={copyError ? "Clipboard access was blocked" : copied ? "Copied" : `Copy ${label}`}
      type="button"
    >
      <svg aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" viewBox="0 0 16 16">
        <rect height="9.5" rx="1.5" width="8.5" x="5.5" y="4.5" />
        <path d="M10.5 2.5h-7a1 1 0 0 0-1 1v8" />
      </svg>
      <span className="sr-only">{copyError ? "Copy failed" : copied ? "Copied" : "Copy"}</span>
    </button>
  );
}

function PaymentRows({
  payments,
  now,
  isDemo,
}: {
  payments: Payment[];
  now: number;
  isDemo: boolean;
}) {
  const navigate = useNavigate();
  return (
    <tbody>
      {payments.map((payment) => (
        <tr
          className="payment-row"
          key={payment.id}
          onClick={(event) => {
            if (!(event.target instanceof Element) || !event.target.closest("button")) {
              navigate(`/payments/${encodeURIComponent(payment.id)}`);
            }
          }}
        >
          <td>
            <Link
              aria-label={`Open payment ${payment.order_reference}`}
              className="order-link"
              onClick={(event) => event.stopPropagation()}
              to={`/payments/${encodeURIComponent(payment.id)}`}
            >
              {payment.order_reference}
            </Link>
            <span className="cell-secondary">{payment.msisdn_masked}</span>
            {isDemo && payment.demo_scenario && (
              <span className="demo-scenario">{payment.demo_scenario.replaceAll("-", " ")}</span>
            )}
            {payment.result_code && (
              <UnverifiedCodeBadge
                code={payment.result_code}
                description={payment.result_description}
              />
            )}
          </td>
          <td><PaymentStatePill payment={payment} /></td>
          <td className="amount-cell">{formatAmount(payment.amount_kes)}</td>
          <td>
            {payment.checkout_request_id ? (
              <span className="copyable-id">
                <span className="monospace id-value">{payment.checkout_request_id}</span>
                <CopyButton label="CheckoutRequestID" value={payment.checkout_request_id} />
              </span>
            ) : <span className="muted">—</span>}
          </td>
          <td>
            {payment.receipt_number ? (
              <span className="copyable-id">
                <span className="monospace">{payment.receipt_number}</span>
                <CopyButton label="receipt number" value={payment.receipt_number} />
              </span>
            ) : <span className="muted">—</span>}
          </td>
          <td>
            <time
              dateTime={payment.created_at}
              title={new Date(payment.created_at).toLocaleString("en-KE", {
                dateStyle: "medium",
                timeStyle: "medium",
                timeZone: "Africa/Nairobi",
              })}
            >
              {ageLabel(payment.created_at, now)}
            </time>
          </td>
        </tr>
      ))}
    </tbody>
  );
}

function QuickFilterButton({
  active,
  children,
  onClick,
}: {
  active: boolean;
  children: ReactNode;
  onClick: () => void;
}) {
  return (
    <button
      aria-pressed={active}
      className={`quick-filter ${active ? "selected" : ""}`}
      onClick={onClick}
      type="button"
    >
      {children}
    </button>
  );
}

function RefreshIcon() {
  return (
    <svg aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" viewBox="0 0 16 16">
      <path d="M13 5V2l-2 2a5.7 5.7 0 0 0-8.1 2.2M3 11v3l2-2a5.7 5.7 0 0 0 8.1-2.2" />
    </svg>
  );
}

export function PaymentsPage() {
  const { api, isDemo } = usePayguard();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryString = searchParams.toString();
  const [now, setNow] = useState(0);
  const { filters, stuck } = useQueryFilters(queryString, now);
  const [items, setItems] = useState<Payment[] | null>(null);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [total, setTotal] = useState(0);
  const [isLoading, setIsLoading] = useState(true);
  const [error, setError] = useState<Error | null>(null);
  const [refreshCount, setRefreshCount] = useState(0);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [lastUpdated, setLastUpdated] = useState<Date | null>(null);
  const [cursorHistory, setCursorHistory] = useState<string[]>([]);
  const hasLoaded = useRef(false);
  const requestSequence = useRef(0);

  const loadPayments = useCallback(async () => {
    if (now === 0) return;
    const sequence = ++requestSequence.current;
    setIsLoading(!hasLoaded.current);
    setError(null);
    try {
      const page = await api.listPayments(filters);
      if (sequence !== requestSequence.current) return;
      setItems(page.items);
      setNextCursor(page.next_cursor);
      setTotal(page.total);
      setLastUpdated(new Date());
    } catch (caught) {
      if (sequence !== requestSequence.current) return;
      setError(
        caught instanceof Error
          ? caught
          : new Error("Payments could not be loaded. Check the connection and retry."),
      );
    } finally {
      if (sequence === requestSequence.current) {
        hasLoaded.current = true;
        setIsLoading(false);
      }
    }
  }, [api, filters, now]);

  useEffect(() => {
    const timer = window.setTimeout(() => setNow(Date.now()), 0);
    return () => window.clearTimeout(timer);
  }, []);

  useEffect(() => {
    void loadPayments();
  }, [loadPayments, refreshCount]);

  useEffect(() => {
    if (!autoRefresh) return undefined;
    const interval = window.setInterval(() => {
      setNow(Date.now());
      setRefreshCount((count) => count + 1);
    }, 30_000);
    return () => window.clearInterval(interval);
  }, [autoRefresh]);

  const visibleCount = items?.length ?? 0;
  const cursor = searchParams.get("cursor") ?? "";
  const selectedStatus = stuck ? "" : searchParams.get("status") ?? "";
  const from = searchParams.get("from") ?? "";
  const to = searchParams.get("to") ?? "";

  function updateFilters(updates: Record<string, string | null>) {
    const next = new URLSearchParams(searchParams);
    next.delete("cursor");
    setCursorHistory([]);
    for (const [key, value] of Object.entries(updates)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
    setSearchParams(next, { replace: true });
  }

  function setQuickFilter(value: "stuck" | "review" | "receipt" | "clear") {
    if (value === "stuck") {
      updateFilters({ status: null, stuck: "10" });
    } else if (value === "review") {
      updateFilters({ status: "needs_review", stuck: null });
    } else if (value === "receipt") {
      updateFilters({ status: "confirmed_receipt_pending", stuck: null });
    } else {
      updateFilters({ status: null, stuck: null });
    }
  }

  function nextPage() {
    if (!nextCursor) return;
    setCursorHistory((history) => [...history, cursor]);
    const next = new URLSearchParams(searchParams);
    next.set("cursor", nextCursor);
    setSearchParams(next, { replace: true });
  }

  function previousPage() {
    if (cursorHistory.length === 0) return;
    const previousCursor = cursorHistory[cursorHistory.length - 1];
    setCursorHistory((history) => history.slice(0, -1));
    const next = new URLSearchParams(searchParams);
    if (previousCursor) next.set("cursor", previousCursor);
    else next.delete("cursor");
    setSearchParams(next, { replace: true });
  }

  return (
    <section aria-labelledby="payments-title">
      <div className="page-heading">
        <div>
          <span className="eyebrow">PAYMENTS</span>
          <h1 id="payments-title">Payment activity</h1>
          <p>Follow payment status and identify transactions that need attention.</p>
        </div>
        <div className="heading-actions">
          <label className="refresh-toggle">
            <input
              checked={autoRefresh}
              onChange={(event) => setAutoRefresh(event.target.checked)}
              type="checkbox"
            />
            <span>Auto-refresh · 30s</span>
          </label>
          <button
            aria-label="Refresh payments"
            className="button button-secondary refresh-button"
            disabled={isLoading}
            onClick={() => setRefreshCount((count) => count + 1)}
          >
            <RefreshIcon /> Refresh
          </button>
        </div>
      </div>

      <div className="quick-filters" aria-label="Saved quick filters">
        <span className="quick-filter-label">Quick filters</span>
        <QuickFilterButton active={stuck} onClick={() => setQuickFilter(stuck ? "clear" : "stuck")}>
          Stuck &gt; 10 min
        </QuickFilterButton>
        <QuickFilterButton
          active={selectedStatus === "needs_review"}
          onClick={() => setQuickFilter(selectedStatus === "needs_review" ? "clear" : "review")}
        >
          Needs review
        </QuickFilterButton>
        <QuickFilterButton
          active={selectedStatus === "confirmed_receipt_pending"}
          onClick={() => setQuickFilter(selectedStatus === "confirmed_receipt_pending" ? "clear" : "receipt")}
        >
          Receipt pending
        </QuickFilterButton>
      </div>

      <section aria-label="Payment filters" className="filter-panel panel">
        <div className="filter-search">
          <label htmlFor="payment-search">Search payments</label>
          <div className="search-input-wrap">
            <svg aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.7" viewBox="0 0 20 20">
              <circle cx="8.5" cy="8.5" r="5.75" />
              <path d="m13 13 4 4" />
            </svg>
            <input
              autoComplete="off"
              id="payment-search"
              onChange={(event) => updateFilters({ q: event.target.value || null })}
              placeholder="Order reference, CheckoutRequestID or receipt"
              type="search"
              value={searchParams.get("q") ?? ""}
            />
          </div>
        </div>
        <div className="filter-field">
          <label htmlFor="status-filter">Status</label>
          <select
            id="status-filter"
            onChange={(event) => updateFilters({
              status: event.target.value || null,
              stuck: null,
            })}
            value={selectedStatus}
          >
            <option value="">All statuses</option>
            {statusOptions.map(([value, label]) => (
              <option key={value} value={value}>{label}</option>
            ))}
          </select>
        </div>
        <div className="filter-field">
          <label htmlFor="from-filter">From</label>
          <input
            id="from-filter"
            onChange={(event) => updateFilters({ from: event.target.value || null })}
            type="date"
            value={from.slice(0, 10)}
          />
        </div>
        <div className="filter-field">
          <label htmlFor="to-filter">To</label>
          <input
            id="to-filter"
            onChange={(event) => updateFilters({ to: event.target.value || null })}
            type="date"
            value={to.slice(0, 10)}
          />
        </div>
        <button
          className="clear-filters"
          onClick={() => {
            setCursorHistory([]);
            setSearchParams(new URLSearchParams(), { replace: true });
          }}
          type="button"
        >
          Clear filters
        </button>
      </section>

      <div aria-live="polite" className="results-summary">
        <span>
          {isLoading && items === null
            ? "Loading payments"
            : `${total.toLocaleString("en-KE")} payment${total === 1 ? "" : "s"}`}
          {visibleCount > 0 && <span className="muted"> · Showing {visibleCount}</span>}
        </span>
        <span className="last-updated">
          {lastUpdated
            ? `Updated ${lastUpdated.toLocaleTimeString("en-KE", { timeZone: "Africa/Nairobi", hour: "2-digit", minute: "2-digit", hour12: false })} EAT`
            : ""}
        </span>
      </div>

      {error && <ErrorPanel error={error} onRetry={() => setRefreshCount((count) => count + 1)} />}
      {!error && isLoading && items === null && <LoadingRows />}
      {!error && !isLoading && items?.length === 0 && (
        <div className="empty-state panel">
          <h2>No payments match these filters</h2>
          <p>Clear a filter or search using an order reference, CheckoutRequestID, or receipt number.</p>
          <button
            className="button button-secondary"
            onClick={() => setSearchParams(new URLSearchParams(), { replace: true })}
          >
            Clear filters
          </button>
        </div>
      )}
      {!error && items && items.length > 0 && (
        <div className="table-card panel">
          <div className="table-scroll" role="region" aria-label="Payments table" tabIndex={0}>
            <table className="payments-table">
              <thead>
                <tr>
                  <th scope="col">Order reference</th>
                  <th scope="col">Status</th>
                  <th scope="col">Amount</th>
                  <th scope="col">CheckoutRequestID</th>
                  <th scope="col">Receipt</th>
                  <th scope="col">Age</th>
                </tr>
              </thead>
              <PaymentRows isDemo={isDemo} now={now} payments={items} />
            </table>
          </div>
          <div className="table-footer">
            <span>
              {cursorHistory.length > 0
                ? `Page ${cursorHistory.length + 1}`
                : cursor
                  ? "Current page"
                  : "Page 1"}
            </span>
            <div className="pagination-actions">
              <button
                className="button button-secondary"
                disabled={cursorHistory.length === 0 || isLoading}
                onClick={previousPage}
              >
                Previous
              </button>
              <button
                className="button button-secondary"
                disabled={!nextCursor || isLoading}
                onClick={nextPage}
              >
                Next
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
