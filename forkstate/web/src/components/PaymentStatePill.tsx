import type { Payment } from "../api";

type StateStyle = {
  label: string;
  className: string;
  icon: "document" | "send" | "clock" | "refresh" | "checkClock" | "check" | "stop" | "cancel" | "alert";
};

const stateStyles: Record<string, StateStyle> = {
  intent_created: { label: "Created", className: "created", icon: "document" },
  push_requested: { label: "Prompt sent", className: "prompt", icon: "send" },
  pending: { label: "Awaiting customer", className: "pending", icon: "clock" },
  verifying: { label: "Unknown (verify)", className: "unknown", icon: "refresh" },
  unknown: { label: "Unknown (verify)", className: "unknown", icon: "refresh" },
  confirmed_receipt_pending: {
    label: "Confirmed - receipt pending",
    className: "receipt-pending",
    icon: "checkClock",
  },
  confirmed: { label: "Confirmed", className: "confirmed", icon: "check" },
  failed: { label: "Failed", className: "failed", icon: "stop" },
  cancelled_by_user: { label: "Cancelled by user", className: "cancelled", icon: "cancel" },
  needs_review: { label: "Needs review", className: "review", icon: "alert" },
};

function StateIcon({ name }: { name: StateStyle["icon"] }) {
  const common = {
    "aria-hidden": true as const,
    className: "state-icon",
    fill: "none",
    stroke: "currentColor",
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
    strokeWidth: 1.8,
    viewBox: "0 0 16 16",
  };

  switch (name) {
    case "document":
      return <svg {...common}><path d="M4 1.8h5l3 3V14H4z" /><path d="M9 2v3h3M6 8h4M6 10.5h4" /></svg>;
    case "send":
      return <svg {...common}><path d="m2 7 11-5-4 12-2.2-5zM6.8 9 13 2" /></svg>;
    case "clock":
      return <svg {...common}><circle cx="8" cy="8" r="5.8" /><path d="M8 4.5v3.8l2.4 1.4" /></svg>;
    case "refresh":
      return <svg {...common}><path d="M13 5V2l-2 2a5.7 5.7 0 0 0-8.1 2.2M3 11v3l2-2a5.7 5.7 0 0 0 8.1-2.2" /><path d="M2.7 6.2H6M10 9.8h3.3" /></svg>;
    case "checkClock":
      return <svg {...common}><circle cx="8" cy="8" r="5.8" /><path d="M8 4.5v3.2l2 1.1M4.3 8.2l1.2 1.2L8 6.8" /></svg>;
    case "check":
      return <svg {...common}><circle cx="8" cy="8" r="5.8" /><path d="m5.1 8.1 1.9 1.8 4-4" /></svg>;
    case "stop":
      return <svg {...common}><rect x="2.2" y="2.2" width="11.6" height="11.6" rx="2" /><path d="M5 8h6" /></svg>;
    case "cancel":
      return <svg {...common}><circle cx="8" cy="8" r="5.8" /><path d="m5.8 5.8 4.4 4.4m0-4.4-4.4 4.4" /></svg>;
    case "alert":
      return <svg {...common}><path d="M8 1.8 14 13H2z" /><path d="M8 5.5v3.2M8 11h.01" /></svg>;
  }
}

export function displayPaymentState(
  payment: Pick<Payment, "status" | "result_code">,
): StateStyle {
  if (payment.status === "failed" && payment.result_code === "1032") {
    return stateStyles.cancelled_by_user;
  }
  return stateStyles[payment.status] ?? stateStyles.unknown;
}

export function PaymentStatePill({
  payment,
}: {
  payment: Pick<Payment, "status" | "result_code">;
}) {
  const state = displayPaymentState(payment);
  return (
    <span className={`state-pill state-${state.className}`}>
      <StateIcon name={state.icon} />
      <span>{state.label}</span>
    </span>
  );
}

export function UnverifiedCodeBadge({
  code,
  description,
}: {
  code: string;
  description?: string;
}) {
  if (code === "0" || code === "1032") return null;
  const detail = description
    ? `Unverified result code ${code}: ${description}`
    : `Unverified result code ${code}`;
  return (
    <span aria-label={detail} className="unverified-badge" tabIndex={0} title={detail}>
      <span aria-hidden="true">!</span>
      <span className="unverified-code">Unverified: {code}</span>
      {description && <span className="unverified-description">{description}</span>}
    </span>
  );
}
