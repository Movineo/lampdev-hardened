import { useState } from "react";
import type { TimelineEvent } from "../api";
import { CopyButton } from "./CopyButton";

function payloadText(payload: Record<string, unknown>, key: string): string {
  const value = payload[key];
  return typeof value === "string" || typeof value === "number"
    ? String(value)
    : "";
}

function formatNairobiTime(value: string): string {
  return new Intl.DateTimeFormat("en-KE", {
    timeZone: "Africa/Nairobi",
    dateStyle: "medium",
    timeStyle: "short",
    hour12: false,
  }).format(new Date(value));
}

function formatRelativeTime(value: string): string {
  const difference = Math.round((Date.now() - Date.parse(value)) / 1000);
  const amount = Math.abs(difference);
  const relative =
    amount < 60
      ? `${amount} sec`
      : amount < 3600
        ? `${Math.round(amount / 60)} min`
        : `${Math.round(amount / 3600)} hr`;
  return difference >= 0 ? `${relative} ago` : `in ${relative}`;
}

export function redactPayload(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(redactPayload);
  if (typeof value !== "object" || value === null) return value;

  return Object.fromEntries(
    Object.entries(value).map(([key, child]) => {
      const normalizedKey = key.toLocaleLowerCase();
      const isSafeMaskedField =
        /(?:msisdn|phone).*masked/.test(normalizedKey);
      const isSensitive =
        !isSafeMaskedField &&
        /(token|secret|passkey|password|authorization|phone|msisdn)/.test(
          normalizedKey,
        );
      return [key, isSensitive ? "[REDACTED]" : redactPayload(child)];
    }),
  );
}

export function eventSummary(event: TimelineEvent): string {
  const payload = event.payload;
  switch (event.type) {
    case "PaymentIntentCreated":
      return `Intent created for ${payloadText(payload, "order_reference")} · KES ${Number(payload.amount_kes ?? 0).toLocaleString("en-KE")}`;
    case "StkPushRequested":
      return `STK prompt requested · attempt ${payloadText(payload, "attempt_id")}`;
    case "StkPushAccepted":
      return `Daraja accepted the prompt request · ${payloadText(payload, "checkout_request_id")}`;
    case "CallbackReceived":
      return `Callback received · ResultCode ${payloadText(payload, "result_code") || "not supplied"}${payloadText(payload, "receipt_number") ? ` · receipt ${payloadText(payload, "receipt_number")}` : ""}`;
    case "VerificationRequested":
      return `STK Push Query requested · ${payloadText(payload, "checkout_request_id")}`;
    case "VerificationResult":
      return `Query ResponseCode ${payloadText(payload, "response_code") || "not recorded"} · ResultCode ${payloadText(payload, "result_code") || "not recorded"}`;
    case "PaymentConfirmed":
      return `Payment confirmed${payloadText(payload, "receipt_number") ? ` · receipt ${payloadText(payload, "receipt_number")}` : " · receipt pending"}`;
    case "PaymentFailed":
      return `Payment marked failed · ${payloadText(payload, "reason")}`;
    case "PaymentMarkedUnknown":
      return `Payment outcome remains unknown · ${payloadText(payload, "reason")}`;
    case "ReconciliationMatched":
      return `Matched to statement line ${payloadText(payload, "statement_line_id")}`;
    case "ReconciliationMismatch":
      return `Reconciliation mismatch · ${payloadText(payload, "reason")}`;
    case "ManualResolution":
      return `Manual resolution: ${payloadText(payload, "decision")} · ${payloadText(payload, "reason")}`;
    default:
      return event.type.replaceAll(/([a-z])([A-Z])/g, "$1 $2");
  }
}

function EventMarkers({ event }: { event: TimelineEvent }) {
  const duplicate =
    event.type === "CallbackReceived" && event.payload.duplicate === true;
  const spoofSuspect =
    event.type === "CallbackReceived" && event.payload.spoof_suspect === true;
  if (!duplicate && !spoofSuspect) return null;
  return (
    <span className="event-markers">
      {duplicate && <span className="event-marker duplicate-marker">Duplicate callback</span>}
      {spoofSuspect && <span className="event-marker spoof-marker">Spoof suspect</span>}
    </span>
  );
}

function EventTime({ value }: { value: string }) {
  const utc = new Date(value).toISOString();
  return (
    <time
      className="event-time"
      dateTime={value}
      title={`${formatRelativeTime(value)} · UTC ${utc}`}
    >
      {formatNairobiTime(value)} EAT
    </time>
  );
}

function EventPayload({ event }: { event: TimelineEvent }) {
  const redacted = redactPayload(event.payload);
  const serialized = JSON.stringify(redacted, null, 2);
  return (
    <details className="event-payload">
      <summary>Redacted payload</summary>
      <div className="payload-actions">
        <CopyButton label={`event ${event.sequence} payload`} value={serialized} />
        <span>Copy redacted JSON</span>
      </div>
      <pre>{serialized}</pre>
    </details>
  );
}

function TimelineRow({ event }: { event: TimelineEvent }) {
  return (
    <li className="timeline-event">
      <span aria-hidden="true" className="timeline-marker" />
      <div className="timeline-event-content">
        <div className="timeline-event-heading">
          <span className="event-sequence">#{event.sequence}</span>
          <span className="event-type-chip">{event.type}</span>
          <EventMarkers event={event} />
          <EventTime value={event.recorded_at} />
        </div>
        <p>{eventSummary(event)}</p>
        <EventPayload event={event} />
      </div>
    </li>
  );
}

function TimelineTable({ events }: { events: TimelineEvent[] }) {
  return (
    <div className="table-scroll event-table-scroll" role="region" aria-label="Payment event table" tabIndex={0}>
      <table className="event-table">
        <thead>
          <tr>
            <th scope="col">Seq</th>
            <th scope="col">Time</th>
            <th scope="col">Event</th>
            <th scope="col">Summary</th>
          </tr>
        </thead>
        <tbody>
          {events.map((event) => (
            <tr key={`${event.sequence}-${event.type}`}>
              <td>{event.sequence}</td>
              <td><EventTime value={event.recorded_at} /></td>
              <td>{event.type}<EventMarkers event={event} /></td>
              <td>{eventSummary(event)}<EventPayload event={event} /></td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export function PaymentTimeline({ events }: { events: TimelineEvent[] }) {
  const [tableView, setTableView] = useState(false);
  const gapNotice = findCallbackGap(events);

  return (
    <section aria-label="Payment event history" className="panel detail-panel">
      <div className="panel-heading timeline-toolbar">
        <div>
          <h2>Event history</h2>
          <p>{events.length} ordered, append-only events</p>
        </div>
        <button
          aria-pressed={tableView}
          className="button button-secondary"
          onClick={() => setTableView((value) => !value)}
          type="button"
        >
          {tableView ? "Timeline view" : "Table view"}
        </button>
      </div>
      {gapNotice && <div className="event-gap-notice">{gapNotice}</div>}
      {events.length === 0 ? (
        <div className="empty-inline">No event history is available for this payment.</div>
      ) : tableView ? (
        <TimelineTable events={events} />
      ) : (
        <ol className="timeline-list">
          {events.map((event) => (
            <TimelineRow event={event} key={`${event.sequence}-${event.type}`} />
          ))}
        </ol>
      )}
    </section>
  );
}

function findCallbackGap(events: TimelineEvent[]): string | null {
  const accepted = events.find((event) => event.type === "StkPushAccepted");
  const firstQuery = events.find((event) => event.type === "VerificationResult");
  if (!accepted || !firstQuery) return null;
  const callbackBeforeQuery = events.some(
    (event) =>
      event.type === "CallbackReceived" && event.sequence < firstQuery.sequence,
  );
  if (callbackBeforeQuery) return null;

  const elapsedMinutes = Math.max(
    0,
    Math.round(
      (Date.parse(firstQuery.recorded_at) - Date.parse(accepted.recorded_at)) /
        60_000,
    ),
  );
  return `No callback was received before query verification (${elapsedMinutes} min after STK acceptance). Poller checked at ${formatNairobiTime(firstQuery.recorded_at)} EAT.`;
}
