import type { TimelineEvent } from "../api";
import type { PaymentFixture } from "./fixtures";

type EventDraft = Pick<TimelineEvent, "type" | "payload">;

function verificationEvents(
  payment: PaymentFixture,
  verificationId: string,
  resultCode: string,
  classification: string,
  options: { receipt?: string; description: string },
): EventDraft[] {
  return [
    {
      type: "VerificationRequested",
      payload: {
        verification_id: verificationId,
        checkout_request_id: payment.checkout_request_id ?? "",
      },
    },
    {
      type: "VerificationResult",
      payload: {
        verification_id: verificationId,
        checkout_request_id: payment.checkout_request_id ?? "",
        response_code: "0",
        result_code: resultCode,
        result_description: options.description,
        classification,
        rule_set_version: "daraja-portal-v2",
        receipt_number: options.receipt ?? "",
        amount_kes: payment.amount_kes,
      },
    },
  ];
}

function callbackEvent(payment: PaymentFixture, duplicate: boolean, spoofSuspect = false): EventDraft {
  return {
    type: "CallbackReceived",
    payload: {
      checkout_request_id: payment.checkout_request_id ?? "",
      result_code: "0",
      result_description: spoofSuspect
        ? "Callback was not accepted as proof and is under review."
        : "The service request is processed successfully.",
      receipt_number: spoofSuspect ? "FAKE7K9M2LC" : payment.receipt_number ?? "",
      raw_payload_hash: `sha256:${payment.id.slice(-12)}${duplicate ? "dup" : "cb"}`,
      duplicate,
      ...(spoofSuspect ? { spoof_suspect: true } : {}),
    },
  };
}

export function buildMockTimeline(payment: PaymentFixture): TimelineEvent[] {
  const drafts: EventDraft[] = [
    {
      type: "PaymentIntentCreated",
      payload: {
        idempotency_key: `demo-${payment.id.slice(-8)}`,
        order_reference: payment.order_reference,
        amount_kes: payment.amount_kes,
        msisdn_masked: payment.msisdn_masked,
      },
    },
  ];

  if (payment.status === "intent_created") {
    return timestampEvents(drafts, payment);
  }

  drafts.push({
    type: "StkPushRequested",
    payload: { attempt_id: `attempt-${payment.id.slice(-8)}` },
  });

  if (payment.checkout_request_id) {
    drafts.push({
      type: "StkPushAccepted",
      payload: {
        merchant_request_id: `ws_MR_${payment.id.slice(-10)}`,
        checkout_request_id: payment.checkout_request_id,
        response_code: "0",
        response_description: "Accepted for processing.",
      },
    });
  }

  switch (payment.scenario) {
    case "duplicate-callback":
      drafts.push(callbackEvent(payment, false), callbackEvent(payment, true));
      drafts.push(
        ...verificationEvents(payment, "verify-duplicate-01", "0", "success", {
          receipt: payment.receipt_number,
          description: "Verified by STK Push Query.",
        }),
        {
          type: "PaymentConfirmed",
          payload: {
            receipt_number: payment.receipt_number ?? "",
            evidence_ref: "verify-duplicate-01",
          },
        },
      );
      break;
    case "missing-callback-recovered-by-polling":
      drafts.push(
        ...verificationEvents(payment, "verify-poll-01", "0", "success", {
          receipt: payment.receipt_number,
          description: "Payment confirmed by STK Push Query.",
        }),
        {
          type: "PaymentConfirmed",
          payload: {
            receipt_number: payment.receipt_number ?? "",
            evidence_ref: "verify-poll-01",
          },
        },
      );
      break;
    case "spoofed-callback":
      drafts.push(callbackEvent(payment, false, true));
      drafts.push(
        ...verificationEvents(payment, "verify-spoof-01", "1037", "unknown_verify", {
          description: "Outcome is not known; verify again.",
        }),
      );
      break;
    case "1037-then-later-success":
      drafts.push(
        ...verificationEvents(payment, "verify-timeout-01", "1037", "unknown_verify", {
          description: "Unverified code; outcome remains unknown.",
        }),
        ...verificationEvents(payment, "verify-success-02", "0", "success", {
          receipt: payment.receipt_number,
          description: "Later query confirmed the payment.",
        }),
        {
          type: "PaymentConfirmed",
          payload: {
            receipt_number: payment.receipt_number ?? "",
            evidence_ref: "verify-success-02",
          },
        },
      );
      break;
    case "timeout-limbo":
      drafts.push(
        ...verificationEvents(payment, "verify-timeout-02", "1037", "unknown_verify", {
          description: "Request timed out; do not treat as a final failure.",
        }),
      );
      break;
    case "double-prompt-prevented":
      break;
    case "reconciliation-mismatch":
      drafts.push(
        ...verificationEvents(payment, "verify-statement-01", "0", "success", {
          receipt: payment.receipt_number,
          description: "Verified by query; statement amount differs.",
        }),
        {
          type: "ReconciliationMismatch",
          payload: {
            receipt_number: payment.receipt_number ?? "",
            ledger_amount_kes: payment.amount_kes,
            statement_amount_kes: payment.amount_kes + 100,
            reason: "Statement amount differs from the ledger amount.",
          },
        },
      );
      break;
    case "query-confirmed-receipt-pending":
      drafts.push(
        ...verificationEvents(payment, "verify-receipt-pending", "0", "success", {
          description: "Query reports success; receipt number is not available.",
        }),
      );
      break;
    case "verified-cancelled-by-user":
      drafts.push(
        ...verificationEvents(payment, "verify-cancelled-01", "1032", "final_failure", {
          description: "Request cancelled by user.",
        }),
        {
          type: "PaymentFailed",
          payload: { reason: "Verified cancellation by user." },
        },
      );
      break;
    case "prompt-sent-awaiting-acceptance":
    case "created-before-stk-push":
      break;
    default:
      if (payment.status === "confirmed" && payment.receipt_number) {
        drafts.push(
          ...verificationEvents(payment, "verify-generic-01", "0", "success", {
            receipt: payment.receipt_number,
            description: payment.result_description ?? "Verified by query.",
          }),
          {
            type: "PaymentConfirmed",
            payload: {
              receipt_number: payment.receipt_number,
              evidence_ref: "verify-generic-01",
            },
          },
        );
      }
  }

  return timestampEvents(drafts, payment);
}

function timestampEvents(drafts: EventDraft[], payment: PaymentFixture): TimelineEvent[] {
  const createdAt = Date.parse(payment.created_at);
  const start = Math.min(createdAt, Date.now() - 60_000);
  const end = Math.max(start, Date.now() - 1_000);
  const span = end - start;

  return drafts.map((draft, index) => ({
    schema_version: 1,
    sequence: index + 1,
    recorded_at: new Date(
      drafts.length === 1 ? end : start + (span * index) / (drafts.length - 1),
    ).toISOString(),
    type: draft.type,
    payload: draft.payload,
  }));
}
