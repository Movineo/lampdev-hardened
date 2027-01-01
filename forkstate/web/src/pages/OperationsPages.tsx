import { useEffect, useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { usePayguard } from "../App";
import type {
  HealthResponse,
  ReconciliationResponse,
  ReplayVerificationResponse,
  ReviewQueueItem,
  ResultCodeRule,
} from "../api";

function PageHeading({ title, description }: { title: string; description: string }) {
  return (
    <header className="page-heading">
      <div>
        <span className="eyebrow">PAYGUARD OPERATIONS</span>
        <h1>{title}</h1>
      </div>
      <p>{description}</p>
    </header>
  );
}

function ErrorPanel({ error }: { error: Error }) {
  return (
    <div className="request-error" role="alert">
      <strong>Operation could not be loaded</strong>
      <p>{error.message}</p>
    </div>
  );
}

export function ReviewQueuePage() {
  const { api } = usePayguard();
  const [items, setItems] = useState<ReviewQueueItem[] | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    api.getReviewQueue().then(setItems).catch(setError);
  }, [api]);
  return (
    <>
      <PageHeading title="Needs review" description="Oldest unresolved payments requiring operator attention." />
      {error && <ErrorPanel error={error} />}
      {items && (
        <section className="panel">
          {items.length === 0 ? (
            <div className="empty-state"><h2>No payments need review</h2></div>
          ) : (
            <div className="table-scroll">
              <table className="payments-table">
                <thead><tr><th>Payment</th><th>Status</th><th>Reason</th><th>Created</th></tr></thead>
                <tbody>{items.map((item) => (
                  <tr key={item.payment_id}>
                    <td><Link className="order-link" to={`/payments/${encodeURIComponent(item.payment_id)}`}>{item.payment_id}</Link></td>
                    <td>{item.status}</td>
                    <td>{item.reason}</td>
                    <td>{new Date(item.created_at).toLocaleString("en-KE", { timeZone: "Africa/Nairobi" })}</td>
                  </tr>
                ))}</tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </>
  );
}

export function ReconciliationPage() {
  const { api } = usePayguard();
  const [file, setFile] = useState<File | null>(null);
  const [timeLayout, setTimeLayout] = useState("2006-01-02 15:04:05");
  const [result, setResult] = useState<ReconciliationResponse | null>(null);
  const [error, setError] = useState<Error | null>(null);
  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!file) {
      setError(new Error("Choose a statement CSV first."));
      return;
    }
    setError(null);
    try {
      const created = await api.createReconciliation(file, timeLayout);
      setResult(await api.getReconciliation(created.id));
    } catch (caught) {
      setError(caught instanceof Error ? caught : new Error("Reconciliation failed."));
    }
  }
  return (
    <>
      <PageHeading title="Reconciliation" description="Compare a statement CSV against the durable payment ledger." />
      {error && <ErrorPanel error={error} />}
      <section className="panel detail-panel">
        <form className="reconciliation-form" onSubmit={submit}>
          <label>Statement CSV<input accept=".csv,text/csv" type="file" onChange={(event) => setFile(event.target.files?.[0] ?? null)} /></label>
          <label>Timestamp layout<input value={timeLayout} onChange={(event) => setTimeLayout(event.target.value)} /></label>
          <button className="button button-primary" type="submit">Run reconciliation</button>
        </form>
        <p className="muted">Settlement timing varies; wallet vs bank movement is T+1 and should not be treated as an immediate mismatch.</p>
      </section>
      {result && (
        <section className="panel detail-panel" style={{ marginTop: 16 }}>
          <h2>Reconciliation {result.id}</h2>
          <pre className="json-preview">{JSON.stringify(result.report ?? result, null, 2)}</pre>
        </section>
      )}
    </>
  );
}

export function ReplayPage() {
  const { api } = usePayguard();
  const [day, setDay] = useState("");
  const [result, setResult] = useState<ReplayVerificationResponse | null>(null);
  const [error, setError] = useState<Error | null>(null);
  async function submit(event: FormEvent) {
    event.preventDefault();
    setError(null);
    try { setResult(await api.verifyReplay(day)); }
    catch (caught) { setError(caught instanceof Error ? caught : new Error("Replay verification failed.")); }
  }
  return (
    <>
      <PageHeading title="Replay and verify" description="Rebuild payment state and compare it with the persisted state hash." />
      {error && <ErrorPanel error={error} />}
      <section className="panel detail-panel">
        <form className="reconciliation-form" onSubmit={submit}>
          <label>UTC day<input required type="date" value={day} onChange={(event) => setDay(event.target.value)} /></label>
          <button className="button button-primary" type="submit">Verify replay</button>
        </form>
      </section>
      {result && (
        <section className="panel detail-panel" style={{ marginTop: 16 }}>
          <h2>{result.identical ? "Replay matched" : "Replay mismatch"}</h2>
          <p>Current hash: <span className="monospace">{result.current_hash}</span></p>
          <p>Replayed hash: <span className="monospace">{result.replayed_hash}</span></p>
          {result.divergent_payment_ids.length > 0 && <p>Divergent payments: {result.divergent_payment_ids.join(", ")}</p>}
        </section>
      )}
    </>
  );
}

export function HealthPage() {
  const { api } = usePayguard();
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    api.getHealth().then(setHealth).catch(setError);
  }, [api]);
  return (
    <>
      <PageHeading title="System health" description="Poller, callback inbox, token, and unresolved-payment status." />
      {error && <ErrorPanel error={error} />}
      {health && (
        <section className="health-grid">
          <div className="panel detail-panel"><span>Poller</span><strong>{health.poller_status}</strong></div>
          <div className="panel detail-panel"><span>Callback inbox</span><strong>{health.queue_depth} pending</strong></div>
          <div className="panel detail-panel"><span>Unknown payments</span><strong>{health.unknown_count}</strong></div>
          <div className="panel detail-panel"><span>Stuck payments</span><strong>{health.stuck_count}</strong></div>
          {health.token_cache_age_seconds !== undefined && <div className="panel detail-panel"><span>Token cache age</span><strong>{Math.floor(health.token_cache_age_seconds / 60)} min</strong></div>}
        </section>
      )}
    </>
  );
}

export function ConfigPage() {
  const { api } = usePayguard();
  const [rules, setRules] = useState<ResultCodeRule[] | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    api.getResultCodes().then(setRules).catch(setError);
  }, [api]);
  return (
    <>
      <PageHeading title="Result-code configuration" description="Read-only operator view of configured provider classifications." />
      {error && <ErrorPanel error={error} />}
      {rules && (
        <section className="panel">
          <div className="table-scroll">
            <table className="payments-table">
              <thead><tr><th>Code</th><th>Classification</th><th>Source</th><th>Verified</th></tr></thead>
              <tbody>{rules.map((rule) => (
                <tr key={rule.code}><td className="monospace">{rule.code}</td><td>{rule.classification}</td><td>{rule.source}</td><td>{rule.verified ? "Yes" : "No"}</td></tr>
              ))}</tbody>
            </table>
          </div>
        </section>
      )}
    </>
  );
}
