import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { Link, useParams, useSearchParams } from "react-router-dom";
import {
  ApiError,
  type Payment,
  type ResolvePaymentRequest,
  type TimelineEvent,
} from "../api";
import { CopyButton } from "../components/CopyButton";
import { PaymentStatePill, UnverifiedCodeBadge } from "../components/PaymentStatePill";
import { PaymentTimeline } from "../components/PaymentTimeline";
import { ResolveDialog } from "../components/ResolveDialog";
import { usePayguard } from "../App";
import { ageLabel, formatAmount } from "../format";

type DetailTab = "summary" | "history" | "verification" | "integrity" | "actions";
type ReleaseStatus = "yes" | "no" | "wait";

const tabs: { id: DetailTab; label: string }[] = [
  { id: "summary", label: "Summary" },
  { id: "history", label: "Event history" },
  { id: "verification", label: "Verification" },
  { id: "integrity", label: "Integrity" },
  { id: "actions", label: "Actions" },
];

function textValue(payload: Record<string, unknown>, key: string): string {
  const value = payload[key];
  return typeof value === "string" || typeof value === "number"
    ? String(value)
    : "";
}

function formatNairobiDate(value: string): string {
  return new Intl.DateTimeFormat("en-KE", {
    timeZone: "Africa/Nairobi",
    dateStyle: "medium",
    timeStyle: "short",
    hour12: false,
  }).format(new Date(value));
}

function paymentDayInNairobi(value: string): string {
  const parts = new Intl.DateTimeFormat("en-CA", {
    timeZone: "Africa/Nairobi",
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  }).formatToParts(new Date(value));
  const part = (type: string) => parts.find((entry) => entry.type === type)?.value ?? "";
  return `${part("year")}-${part("month")}-${part("day")}`;
}

function isFinal(payment: Payment): boolean {
  return payment.status === "confirmed" || payment.status === "failed";
}

function successfulVerification(event: TimelineEvent, payment: Payment): boolean {
  return (
    event.type === "VerificationResult" &&
    event.payload.classification === "success" &&
    textValue(event.payload, "result_code") === "0" &&
    Number(event.payload.amount_kes) === payment.amount_kes
  );
}

function hasConfirmedEvidence(payment: Payment, events: TimelineEvent[]): boolean {
  if (events.some((event) => successfulVerification(event, payment))) return true;

  const matchedLines = new Set(
    events
      .filter((event) => event.type === "ReconciliationMatched")
      .filter((event) => Number(event.payload.amount_kes) === payment.amount_kes)
      .map((event) => textValue(event.payload, "statement_line_id"))
      .filter(Boolean),
  );
  const confirmedReferences = events
    .filter((event) => event.type === "PaymentConfirmed")
    .map((event) => textValue(event.payload, "evidence_ref"));
  return confirmedReferences.some((reference) => matchedLines.has(reference));
}

function releaseDecision(payment: Payment, events: TimelineEvent[]): {
  status: ReleaseStatus;
  title: string;
  reason: string;
} {
  if (
    (payment.status === "confirmed" ||
      payment.status === "confirmed_receipt_pending") &&
    hasConfirmedEvidence(payment, events)
  ) {
    return {
      status: "yes",
      title: "Yes: confirmed and verified",
      reason:
        payment.status === "confirmed_receipt_pending"
          ? "A successful STK Push Query verified the amount. The receipt number is still pending."
          : "A successful query or matching statement line is present in the event history. A callback alone is never proof.",
    };
  }
  if (payment.status === "unknown" || payment.status === "verifying") {
    return {
      status: "wait",
      title: "Wait: outcome is unknown",
      reason: "Verification is still required. Do not release goods based on a callback or timeout.",
    };
  }
  if (payment.result_code === "1037") {
    return {
      status: "wait",
      title: "Wait: outcome is unknown",
      reason: "ResultCode 1037 is not an official final failure. Verify again before deciding.",
    };
  }
  if (
    payment.status === "confirmed" ||
    payment.status === "confirmed_receipt_pending"
  ) {
    return {
      status: "no",
      title: "No: verification evidence is unavailable",
      reason: "The timeline does not contain matching query or statement evidence. Do not release goods until the record is verified.",
    };
  }
  if (events.some((event) => event.type === "CallbackReceived")) {
    return {
      status: "no",
      title: "No: not confirmed",
      reason: "A callback was received, but callbacks are hints only. This payment has not been confirmed by verification.",
    };
  }
  return {
    status: "no",
    title: "No: not confirmed",
    reason:
      payment.status === "needs_review"
        ? "This payment needs review before goods can be released."
        : "The payment has not reached a verified confirmed state.",
  };
}

function collectEvidenceOptions(events: TimelineEvent[]): { value: string; label: string }[] {
  return events.flatMap((event) => {
    if (event.type === "VerificationResult" && event.payload.classification === "success") {
      const id = textValue(event.payload, "verification_id");
      return id
        ? [{ value: id, label: `STK query ${id} · ResultCode ${textValue(event.payload, "result_code")}` }]
        : [];
    }
    if (event.type === "ReconciliationMatched") {
      const id = textValue(event.payload, "statement_line_id");
      return id ? [{ value: id, label: `Statement line ${id}` }] : [];
    }
    return [];
  });
}

function ReleaseAnswer({ payment, events }: { payment: Payment; events: TimelineEvent[] }) {
  const decision = releaseDecision(payment, events);
  const icon = decision.status === "yes" ? "✓" : decision.status === "wait" ? "…" : "×";
  return (
    <section aria-labelledby="release-answer-title" className={`release-answer release-${decision.status}`}>
      <span aria-hidden="true" className="release-icon">{icon}</span>
      <div>
        <h2 id="release-answer-title">Can I release the goods?</h2>
        <strong>{decision.title}</strong>
        <p>{decision.reason}</p>
      </div>
    </section>
  );
}

function CopyableValue({ label, value }: { label: string; value?: string }) {
  return (
    <div className="detail-reference">
      <span>{label}</span>
      {value ? (
        <div className="copyable-id">
          <span className="monospace id-value">{value}</span>
          <CopyButton label={label} value={value} />
        </div>
      ) : <strong className="muted">Not available</strong>}
    </div>
  );
}

function SummaryPanel({ payment, events, now }: { payment: Payment; events: TimelineEvent[]; now: number }) {
  const latestResult = [...events].reverse().find(
    (event) => event.type === "VerificationResult" || event.type === "CallbackReceived",
  );
  const resultCode = latestResult
    ? textValue(latestResult.payload, "result_code")
    : payment.result_code;
  const resultDescription = latestResult
    ? textValue(latestResult.payload, "result_description")
    : payment.result_description;

  return (
    <div className="detail-tab-content">
      <section className="panel detail-panel">
        <div className="payment-summary-heading">
          <div>
            <span className="eyebrow">PAYMENT STATE</span>
            <PaymentStatePill payment={payment} />
          </div>
          <div className="summary-amount">
            <span>Amount</span>
            <strong>{formatAmount(payment.amount_kes)}</strong>
          </div>
        </div>
        <div className="detail-reference-grid">
          <CopyableValue label="Payment ID" value={payment.id} />
          <CopyableValue label="Order reference" value={payment.order_reference} />
          <CopyableValue label="CheckoutRequestID" value={payment.checkout_request_id} />
          <CopyableValue label="M-Pesa receipt" value={payment.receipt_number} />
          <div className="detail-reference">
            <span>Customer phone</span>
            <strong>{payment.msisdn_masked}</strong>
          </div>
          <div className="detail-reference">
            <span>Created</span>
            <strong title={new Date(payment.created_at).toISOString()}>
              {formatNairobiDate(payment.created_at)} EAT · {ageLabel(payment.created_at, now)}
            </strong>
          </div>
        </div>
        {resultCode && (
          <div className="detail-result-code">
            <span>Latest raw ResultCode: <strong className="monospace">{resultCode}</strong></span>
            <UnverifiedCodeBadge code={resultCode} description={resultDescription} />
            {resultDescription && <p>{resultDescription}</p>}
          </div>
        )}
      </section>
      <ReleaseAnswer events={events} payment={payment} />
      <div className="detail-note">
        Callback received and verified by query are separate events. A callback alone never confirms payment.
      </div>
    </div>
  );
}

function VerificationPanel({ events }: { events: TimelineEvent[] }) {
  const requests = events.filter((event) => event.type === "VerificationRequested");
  const results = events.filter((event) => event.type === "VerificationResult");

  return (
    <section className="panel detail-panel">
      <div className="panel-heading">
        <div>
          <h2>STK Push Query attempts</h2>
          <p>Query ResponseCode is about the query request; ResultCode is the payment outcome.</p>
        </div>
      </div>
      {results.length === 0 ? (
        <div className="empty-inline">
          No STK Push Query result is recorded. A callback is not a substitute for verification.
        </div>
      ) : (
        <div className="table-scroll" role="region" aria-label="Verification attempts" tabIndex={0}>
          <table className="verification-table">
            <thead>
              <tr>
                <th scope="col">Attempt</th>
                <th scope="col">Time</th>
                <th scope="col">Query ResponseCode</th>
                <th scope="col">Payment ResultCode</th>
                <th scope="col">Classification</th>
                <th scope="col">Receipt</th>
              </tr>
            </thead>
            <tbody>
              {results.map((result) => {
                const verificationId = textValue(result.payload, "verification_id");
                const request = requests.find(
                  (event) => textValue(event.payload, "verification_id") === verificationId,
                );
                const resultCode = textValue(result.payload, "result_code");
                const description = textValue(result.payload, "result_description");
                const responseCode = textValue(result.payload, "response_code");
                return (
                  <tr key={`${result.sequence}-${verificationId}`}>
                    <td className="monospace">{verificationId || `#${result.sequence}`}</td>
                    <td title={new Date(result.recorded_at).toISOString()}>
                      {formatNairobiDate(result.recorded_at)} EAT
                      {request && <span className="cell-secondary">Requested at {formatNairobiDate(request.recorded_at)} EAT</span>}
                    </td>
                    <td>
                      {responseCode || <span className="muted">Not recorded by current API</span>}
                      <span className="cell-secondary">Query request status</span>
                    </td>
                    <td>
                      <strong className="monospace">{resultCode || "Not recorded"}</strong>
                      {resultCode && <UnverifiedCodeBadge code={resultCode} description={description} />}
                      <span className="cell-secondary">{description || "Description not recorded by current API"}</span>
                    </td>
                    <td>
                      <span className={`classification-chip ${result.payload.classification === "success" ? "classification-success" : ""}`}>
                        {textValue(result.payload, "classification") || "not recorded"}
                      </span>
                      {textValue(result.payload, "rule_set_version") && (
                        <span className="cell-secondary">Rules {textValue(result.payload, "rule_set_version")}</span>
                      )}
                    </td>
                    <td className="monospace">{textValue(result.payload, "receipt_number") || "Pending"}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
      <div className="detail-note">
        Only ResultCodes 0 and 1032 are documented in the current official reference pack. Other codes remain unverified and must not be treated as final failures.
      </div>
    </section>
  );
}

function IntegrityPanel({
  api,
  detailHash,
  timelineHash,
  payment,
  isDemo,
}: {
  api: ReturnType<typeof usePayguard>["api"];
  detailHash: string;
  timelineHash: string;
  payment: Payment;
  isDemo: boolean;
}) {
  const [day, setDay] = useState(paymentDayInNairobi(payment.created_at));
  const [running, setRunning] = useState(false);
  const [replay, setReplay] = useState<{
    identical: boolean;
    current_hash: string;
    replayed_hash: string;
    divergent_payment_ids: string[];
  } | null>(null);
  const [error, setError] = useState("");
  const hashMatches = detailHash !== "" && detailHash === timelineHash;

  async function runReplay() {
    setRunning(true);
    setReplay(null);
    setError("");
    try {
      const result = await api.verifyReplay(day);
      setReplay(result);
    } catch (caught) {
      const requestId =
        caught instanceof ApiError && caught.requestId
          ? ` Request ID: ${caught.requestId}`
          : "";
      setError(
        `${caught instanceof Error ? caught.message : "Replay verification failed."}${requestId}`,
      );
    } finally {
      setRunning(false);
    }
  }

  return (
    <div className="detail-tab-content">
      <section className="panel detail-panel">
        <div className="panel-heading">
          <div>
            <h2>History integrity</h2>
            <p>Compare the detail and timeline history hashes returned by the API.</p>
          </div>
          <span className={`integrity-status ${hashMatches ? "integrity-ok" : "integrity-warning"}`}>
            {hashMatches ? "History hash consistent" : "History hash unavailable or mismatched"}
          </span>
        </div>
        <div className="integrity-hash">
          <span>History hash</span>
          {detailHash ? (
            <div className="copyable-id">
              <code className="monospace">{detailHash}</code>
              <CopyButton label="history hash" value={detailHash} />
            </div>
          ) : <strong className="muted">Not returned</strong>}
        </div>
        <div className="integrity-check-row">
          <span className="integrity-check-icon" aria-hidden="true">{hashMatches ? "✓" : "!"}</span>
          <div>
            <strong>{hashMatches ? "Detail and timeline hashes match" : "Hash comparison incomplete"}</strong>
            <p>{hashMatches ? "The backend returned the same history hash for both views." : "The API did not return matching hashes. Check the backend response before relying on this timeline."}</p>
          </div>
        </div>
        <div className="integrity-check-row">
          <span className="integrity-check-icon integrity-neutral" aria-hidden="true">—</span>
          <div>
            <strong>Per-event hash chain</strong>
            <p>The current timeline API does not expose per-event hashes, so the UI cannot verify the event chain independently.</p>
          </div>
        </div>
      </section>

      <section className="panel detail-panel replay-inline">
        <div>
          <h2>Replay and verify</h2>
          <p>Replay a day and compare the calculated state hash with the recorded state hash.</p>
        </div>
        {isDemo && (
          <div className="detail-note">
            Demo replay compares deterministic fixture data; it is not a live ledger verification.
          </div>
        )}
        <div className="replay-controls">
          <label htmlFor="payment-replay-day">Day (Nairobi)</label>
          <input
            id="payment-replay-day"
            onChange={(event) => setDay(event.target.value)}
            type="date"
            value={day}
          />
          <button
            className="button button-primary"
            disabled={!day || running}
            onClick={() => void runReplay()}
            type="button"
          >
            {running ? "Verifying…" : "Replay and verify"}
          </button>
        </div>
        {error && <p className="field-error" role="alert">{error}</p>}
        {replay && (
          <div className={`replay-result ${replay.identical ? "replay-match" : "replay-mismatch"}`} role="status">
            <strong>{replay.identical ? "State hashes are identical" : "State hashes differ"}</strong>
            <div><span>Recorded</span><code className="monospace">{replay.current_hash}</code></div>
            <div><span>Replayed</span><code className="monospace">{replay.replayed_hash}</code></div>
            {replay.divergent_payment_ids.length > 0 && (
              <div>
                <span>Divergent payments</span>
                <ul>{replay.divergent_payment_ids.map((id) => <li key={id}>{id}</li>)}</ul>
              </div>
            )}
          </div>
        )}
      </section>
    </div>
  );
}

function DetailTabs({
  active,
  onSelect,
}: {
  active: DetailTab;
  onSelect: (tab: DetailTab) => void;
}) {
  function onKeyDown(event: KeyboardEvent<HTMLButtonElement>) {
    const current = tabs.findIndex((tab) => tab.id === active);
    if (event.key !== "ArrowRight" && event.key !== "ArrowLeft") return;
    event.preventDefault();
    const direction = event.key === "ArrowRight" ? 1 : -1;
    const next = tabs[(current + direction + tabs.length) % tabs.length];
    onSelect(next.id);
    window.setTimeout(() => document.getElementById(`detail-tab-${next.id}`)?.focus(), 0);
  }

  return (
    <div aria-label="Payment detail sections" className="detail-tabs" role="tablist">
      {tabs.map((tab) => (
        <button
          aria-controls="payment-detail-panel"
          aria-selected={active === tab.id}
          className="detail-tab"
          id={`detail-tab-${tab.id}`}
          key={tab.id}
          onClick={() => onSelect(tab.id)}
          onKeyDown={onKeyDown}
          role="tab"
          tabIndex={active === tab.id ? 0 : -1}
          type="button"
        >
          {tab.label}
        </button>
      ))}
    </div>
  );
}

function ActionsPanel({
  payment,
  onResolve,
}: {
  payment: Payment;
  onResolve: () => void;
}) {
  return (
    <section className="panel detail-panel">
      <div className="panel-heading">
        <div>
          <h2>Manual resolution</h2>
          <p>Append a resolution event with an authenticated actor and a mandatory reason.</p>
        </div>
      </div>
      {isFinal(payment) ? (
        <div className="detail-note">
          This payment is final. Its event history cannot be edited or deleted.
        </div>
      ) : (
        <>
          <div className="action-policy">
            <strong>Resolution does not erase history.</strong>
            <p>Confirm requires existing successful verification or matching statement evidence. The service derives the actor from the authenticated session.</p>
          </div>
          <button className="button button-primary" onClick={onResolve} type="button">
            Resolve manually
          </button>
        </>
      )}
    </section>
  );
}

export function PaymentDetailPage() {
  const { id = "" } = useParams();
  const { api, isDemo } = usePayguard();
  const [searchParams, setSearchParams] = useSearchParams();
  const requestedTab = searchParams.get("tab");
  const activeTab: DetailTab = tabs.some((tab) => tab.id === requestedTab)
    ? (requestedTab as DetailTab)
    : "summary";
  const [payment, setPayment] = useState<Payment | null>(null);
  const [detailHash, setDetailHash] = useState("");
  const [timelineHash, setTimelineHash] = useState("");
  const [events, setEvents] = useState<TimelineEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<Error | null>(null);
  const [dialogOpen, setDialogOpen] = useState(false);
  const [autoRefresh, setAutoRefresh] = useState(true);
  const [now, setNow] = useState(0);
  const requestSequence = useRef(0);

  const loadPayment = useCallback(async () => {
    const sequence = ++requestSequence.current;
    setLoadError(null);
    try {
      const [detail, timeline] = await Promise.all([
        api.getPayment(id),
        api.getTimeline(id),
      ]);
      if (sequence !== requestSequence.current) return;
      setPayment(detail.payment);
      setDetailHash(detail.history_hash);
      setTimelineHash(timeline.history_hash);
      setEvents(timeline.events);
    } catch (error) {
      if (sequence === requestSequence.current) {
        setLoadError(
          error instanceof Error
            ? error
            : new Error("Payment details could not be loaded."),
        );
      }
    } finally {
      if (sequence === requestSequence.current) setLoading(false);
    }
  }, [api, id]);

  useEffect(() => {
    const timer = window.setTimeout(() => void loadPayment(), 0);
    return () => {
      window.clearTimeout(timer);
      requestSequence.current += 1;
    };
  }, [loadPayment]);

  useEffect(() => {
    const timer = window.setTimeout(() => setNow(Date.now()), 0);
    const interval = window.setInterval(() => setNow(Date.now()), 30_000);
    return () => {
      window.clearTimeout(timer);
      window.clearInterval(interval);
    };
  }, []);

  useEffect(() => {
    if (!autoRefresh || !payment || isFinal(payment) || dialogOpen) return undefined;
    const interval = window.setInterval(() => void loadPayment(), 30_000);
    return () => window.clearInterval(interval);
  }, [autoRefresh, dialogOpen, loadPayment, payment]);

  const evidenceOptions = useMemo(() => collectEvidenceOptions(events), [events]);
  const setTab = useCallback((tab: DetailTab) => {
    const next = new URLSearchParams(searchParams);
    if (tab === "summary") next.delete("tab");
    else next.set("tab", tab);
    setSearchParams(next, { replace: true });
  }, [searchParams, setSearchParams]);

  async function appendResolution(resolution: ResolvePaymentRequest) {
    await api.resolvePayment(id, resolution);
    setDialogOpen(false);
    await loadPayment(false);
  }

  const displayPayment = payment?.id === id ? payment : null;

  if (loading && !displayPayment) {
    return (
      <section aria-busy="true" aria-labelledby="payment-detail-title">
        <div className="page-heading">
          <div><span className="eyebrow">PAYMENT DETAIL</span><h1 id="payment-detail-title">Loading payment</h1></div>
        </div>
        <div className="detail-skeleton panel"><span /><span /><span /></div>
      </section>
    );
  }

  if (!displayPayment && loadError) {
    const requestId = loadError instanceof ApiError ? loadError.requestId : undefined;
    return (
      <section className="detail-error panel" aria-labelledby="payment-error-title">
        <span className="eyebrow">PAYMENT DETAIL</span>
        <h1 id="payment-error-title">Payment could not be loaded</h1>
        <p>{loadError.message}</p>
        {requestId && <p className="monospace">Request ID: {requestId}</p>}
        <div className="inline-actions">
          <button className="button button-secondary" onClick={() => {
            setLoading(true);
            void loadPayment();
          }} type="button">Retry</button>
          <Link className="button button-quiet" to="/payments">Return to payments</Link>
        </div>
      </section>
    );
  }

  if (!displayPayment) return null;

  const finalPayment = isFinal(displayPayment);
  const panel = (() => {
    switch (activeTab) {
      case "summary":
        return <SummaryPanel events={events} now={now} payment={displayPayment} />;
      case "history":
        return <PaymentTimeline events={events} />;
      case "verification":
        return <VerificationPanel events={events} />;
      case "integrity":
        return (
          <IntegrityPanel
            api={api}
            detailHash={detailHash}
            isDemo={isDemo}
            payment={displayPayment}
            timelineHash={timelineHash}
          />
        );
      case "actions":
        return <ActionsPanel onResolve={() => setDialogOpen(true)} payment={displayPayment} />;
    }
  })();

  return (
    <section aria-labelledby="payment-detail-title">
      <div className="page-heading detail-page-heading">
        <div>
          <Link className="back-link" to="/payments">← Payments</Link>
          <span className="eyebrow">PAYMENT DETAIL</span>
          <h1 id="payment-detail-title">{displayPayment.order_reference}</h1>
          <p className="detail-subtitle">
            <span className="monospace">{displayPayment.id}</span>
            <CopyButton label="payment ID" value={displayPayment.id} />
          </p>
        </div>
        <div className="heading-actions detail-heading-actions">
          {!finalPayment && (
            <label className="refresh-toggle">
              <input
                checked={autoRefresh}
                onChange={(event) => setAutoRefresh(event.target.checked)}
                type="checkbox"
              />
              <span>Auto-refresh · 30s</span>
            </label>
          )}
          <button
            className="button button-secondary"
            disabled={loading}
            onClick={() => void loadPayment()}
            type="button"
          >
            Refresh
          </button>
        </div>
      </div>
      {loadError && (
        <div className="inline-error" role="alert">
          Could not refresh payment: {loadError.message}
          {loadError instanceof ApiError && loadError.requestId && ` · Request ID: ${loadError.requestId}`}
        </div>
      )}
      <DetailTabs active={activeTab} onSelect={setTab} />
      <div
        aria-labelledby={`detail-tab-${activeTab}`}
        className="detail-tabpanel"
        id="payment-detail-panel"
        role="tabpanel"
        tabIndex={0}
      >
        {panel}
      </div>
      {dialogOpen && (
        <ResolveDialog
          api={api}
          evidenceOptions={evidenceOptions}
          onClose={() => setDialogOpen(false)}
          onResolve={appendResolution}
          open={dialogOpen}
        />
      )}
    </section>
  );
}
