import { createHash } from "node:crypto";
import type { IncomingMessage, ServerResponse } from "node:http";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { defineConfig } from "vite";
import type {
  PaymentDetailResponse,
  PaymentListResponse,
  PaymentTimelineResponse,
  TimelineEvent,
} from "./src/api";
import { paymentFixtures, type PaymentFixture } from "./src/data/fixtures";
import { buildMockTimeline } from "./src/data/mockTimeline";

const pageSize = 5;
const demoToken = "Bearer payguard-local-demo";
const demoOperator = "demo-operator";

interface DemoRecord {
  payment: PaymentFixture;
  events: TimelineEvent[];
}

function jsonResponse(
  response: ServerResponse,
  status: number,
  value: unknown,
): void {
  response.statusCode = status;
  response.setHeader("Content-Type", "application/json; charset=utf-8");
  response.setHeader("Cache-Control", "no-store");
  response.end(JSON.stringify(value));
}

function historyHash(events: TimelineEvent[]): string {
  return createHash("sha256").update(JSON.stringify(events)).digest("hex");
}

function dateBoundary(value: string, endOfDay: boolean): number | undefined {
  const normalized =
    /^\d{4}-\d{2}-\d{2}$/.test(value) && endOfDay
      ? `${value}T23:59:59.999+03:00`
      : /^\d{4}-\d{2}-\d{2}$/.test(value)
        ? `${value}T00:00:00.000+03:00`
        : value;
  const timestamp = Date.parse(normalized);
  return Number.isNaN(timestamp) ? undefined : timestamp;
}

function readJsonBody(request: IncomingMessage): Promise<unknown> {
  return new Promise((resolve, reject) => {
    request.setEncoding("utf8");
    let body = "";
    request.on("data", (chunk: string) => {
      body += chunk;
      if (body.length > 65_536) reject(new Error("Request body is too large."));
    });
    request.on("end", () => {
      try {
        resolve(JSON.parse(body));
      } catch {
        reject(new Error("Request body must contain valid JSON."));
      }
    });
    request.on("error", reject);
  });
}

function appendEvent(
  record: DemoRecord,
  type: string,
  payload: Record<string, unknown>,
): void {
  record.events.push({
    schema_version: 1,
    sequence: record.events.length + 1,
    recorded_at: new Date().toISOString(),
    type,
    payload,
  });
}

function mockPaymentsApi(): Plugin {
  const records = new Map<string, DemoRecord>(
    paymentFixtures.map((payment) => [
      payment.id,
      { payment: { ...payment }, events: buildMockTimeline(payment) },
    ]),
  );

  function getPaymentResponse(record: DemoRecord): PaymentDetailResponse {
    const payment: PaymentDetailResponse["payment"] = {
      id: record.payment.id,
      order_reference: record.payment.order_reference,
      amount_kes: record.payment.amount_kes,
      msisdn_masked: record.payment.msisdn_masked,
      status: record.payment.status,
      created_at: record.payment.created_at,
      ...(record.payment.checkout_request_id
        ? { checkout_request_id: record.payment.checkout_request_id }
        : {}),
      ...(record.payment.receipt_number
        ? { receipt_number: record.payment.receipt_number }
        : {}),
      ...(record.payment.result_code
        ? { result_code: record.payment.result_code }
        : {}),
      ...(record.payment.result_description
        ? { result_description: record.payment.result_description }
        : {}),
    };
    return { payment, history_hash: historyHash(record.events) };
  }

  return {
    name: "payguard-mock-payments-api",
    configureServer(server) {
      server.middlewares.use((request, response, next) => {
        const url = new URL(request.url ?? "/", "http://localhost");
        if (!url.pathname.startsWith("/v1/")) {
          next();
          return;
        }

        if (request.headers.authorization !== demoToken) {
          jsonResponse(response, 401, {
            error: "The local mock only accepts the Open local demo session",
            requestId: "mock-demo-session-required",
          });
          return;
        }

        if (request.method === "GET" && url.pathname === "/v1/payments") {
          const query = url.searchParams;
          const statusFilters = (query.get("status") ?? "")
            .split(",")
            .map((status) => status.trim())
            .filter(Boolean);
          const search = (query.get("q") ?? "").trim().toLocaleLowerCase();
          const from = query.get("from");
          const to = query.get("to");
          const fromTime = from ? dateBoundary(from, false) : undefined;
          const toTime = to ? dateBoundary(to, true) : undefined;

          if ((from && fromTime === undefined) || (to && toTime === undefined)) {
            jsonResponse(response, 400, {
              error: "from and to must be ISO dates or timestamps",
              requestId: "mock-invalid-date-filter",
            });
            return;
          }

          const offsetText = query.get("cursor") ?? "0";
          const offset = Number(offsetText);
          if (!Number.isSafeInteger(offset) || offset < 0) {
            jsonResponse(response, 400, {
              error: "cursor must be a non-negative page offset",
              requestId: "mock-invalid-cursor",
            });
            return;
          }

          const filtered = [...records.values()]
            .map((record) => record.payment)
            .filter((payment) => {
              const paymentStatus =
                payment.status === "failed" && payment.result_code === "1032"
                  ? "cancelled_by_user"
                  : payment.status;
              if (
                statusFilters.length > 0 &&
                !statusFilters.includes(paymentStatus)
              ) {
                return false;
              }
              const searchable = [
                payment.order_reference,
                payment.checkout_request_id,
                payment.receipt_number,
              ]
                .filter(Boolean)
                .join(" ")
                .toLocaleLowerCase();
              if (search && !searchable.includes(search)) return false;

              const createdAt = Date.parse(payment.created_at);
              if (fromTime !== undefined && createdAt < fromTime) return false;
              if (toTime !== undefined && createdAt > toTime) return false;
              return true;
            })
            .sort(
              (left, right) =>
                Date.parse(right.created_at) - Date.parse(left.created_at),
            );
          const payments = filtered.slice(offset, offset + pageSize);
          const nextOffset = offset + payments.length;
          const result: PaymentListResponse = {
            items: payments.map((payment) => {
              const { scenario, ...record } = payment;
              return { ...record, demo_scenario: scenario };
            }),
            next_cursor: nextOffset < filtered.length ? String(nextOffset) : null,
            total: filtered.length,
          };
          jsonResponse(response, 200, result);
          return;
        }

        if (request.method === "GET" && url.pathname === "/v1/session") {
          jsonResponse(response, 200, { principal: demoOperator });
          return;
        }

        if (request.method === "GET" && url.pathname === "/v1/replay/verify") {
          const day = url.searchParams.get("day") ?? "";
          if (!/^\d{4}-\d{2}-\d{2}$/.test(day)) {
            jsonResponse(response, 400, {
              error: "day must use YYYY-MM-DD",
              requestId: "mock-invalid-replay-day",
            });
            return;
          }
          const digest = createHash("sha256")
            .update(
              JSON.stringify(
                [...records.values()].map((record) => ({
                  id: record.payment.id,
                  hash: historyHash(record.events),
                })),
              ),
            )
            .digest("hex");
          jsonResponse(response, 200, {
            day,
            identical: true,
            current_hash: digest,
            replayed_hash: digest,
            divergent_payment_ids: [],
          });
          return;
        }

        const timelineMatch = url.pathname.match(
          /^\/v1\/payments\/([^/]+)\/timeline$/,
        );
        if (request.method === "GET" && timelineMatch) {
          const record = records.get(decodeURIComponent(timelineMatch[1]));
          if (!record) {
            jsonResponse(response, 404, {
              error: "Payment not found",
              requestId: "mock-payment-not-found",
            });
            return;
          }
          const result: PaymentTimelineResponse = {
            payment_id: record.payment.id,
            history_hash: historyHash(record.events),
            events: record.events,
          };
          jsonResponse(response, 200, result);
          return;
        }

        const resolveMatch = url.pathname.match(
          /^\/v1\/payments\/([^/]+)\/resolve$/,
        );
        if (request.method === "POST" && resolveMatch) {
          void readJsonBody(request)
            .then((body) => {
              if (typeof body !== "object" || body === null) {
                jsonResponse(response, 400, {
                  error: "Resolution body must be an object.",
                  requestId: "mock-invalid-resolution",
                });
                return;
              }
              const resolution = body as Record<string, unknown>;
              const decision = resolution.decision;
              const reason =
                typeof resolution.reason === "string"
                  ? resolution.reason.trim()
                  : "";
              const evidenceRef =
                typeof resolution.evidence_ref === "string"
                  ? resolution.evidence_ref
                  : "";
              const record = records.get(decodeURIComponent(resolveMatch[1]));
              if (!record) {
                jsonResponse(response, 404, {
                  error: "Payment not found",
                  requestId: "mock-payment-not-found",
                });
                return;
              }
              if (
                !["confirm", "fail", "needs_review"].includes(String(decision)) ||
                reason.length === 0
              ) {
                jsonResponse(response, 400, {
                  error: "Choose an outcome and enter a reason.",
                  requestId: "mock-invalid-resolution",
                });
                return;
              }
              if (
                record.payment.status === "confirmed" ||
                record.payment.status === "failed"
              ) {
                jsonResponse(response, 409, {
                  error: "Final payments cannot be manually resolved.",
                  requestId: "mock-payment-final",
                });
                return;
              }

              let receiptNumber = "";
              if (decision === "confirm") {
                const verification = record.events.find((event) => {
                  const payload = event.payload;
                  return (
                    event.type === "VerificationResult" &&
                    payload.verification_id === evidenceRef &&
                    payload.classification === "success"
                  );
                });
                const statement = record.events.find(
                  (event) =>
                    event.type === "ReconciliationMatched" &&
                    event.payload.statement_line_id === evidenceRef,
                );
                if (!verification && !statement) {
                  jsonResponse(response, 409, {
                    error:
                      "Confirmation requires an existing successful verification or matching statement line.",
                    requestId: "mock-confirmation-evidence-required",
                  });
                  return;
                }
                const evidenceEvent = verification ?? statement;
                receiptNumber =
                  typeof evidenceEvent?.payload.receipt_number === "string"
                    ? evidenceEvent.payload.receipt_number
                    : "";
              }

              appendEvent(record, "ManualResolution", {
                actor: demoOperator,
                reason,
                decision,
                ...(evidenceRef ? { evidence_ref: evidenceRef } : {}),
              });
              if (decision === "confirm") {
                appendEvent(record, "PaymentConfirmed", {
                  receipt_number: receiptNumber,
                  evidence_ref: evidenceRef,
                });
                record.payment.status = "confirmed";
                record.payment.receipt_number = receiptNumber || undefined;
              } else if (decision === "fail") {
                appendEvent(record, "PaymentFailed", {
                  reason: "Manual resolution marked payment as failed.",
                });
                record.payment.status = "failed";
              } else {
                record.payment.status = "needs_review";
              }
              record.payment.result_description = reason;
              jsonResponse(response, 200, getPaymentResponse(record));
            })
            .catch((error: unknown) => {
              jsonResponse(response, 400, {
                error:
                  error instanceof Error
                    ? error.message
                    : "Resolution request could not be parsed.",
                requestId: "mock-invalid-resolution",
              });
            });
          return;
        }

        const paymentMatch = url.pathname.match(/^\/v1\/payments\/([^/]+)$/);
        if (request.method === "GET" && paymentMatch) {
          const record = records.get(decodeURIComponent(paymentMatch[1]));
          if (!record) {
            jsonResponse(response, 404, {
              error: "Payment not found",
              requestId: "mock-payment-not-found",
            });
            return;
          }
          jsonResponse(response, 200, getPaymentResponse(record));
          return;
        }

        jsonResponse(response, 404, {
          error: "Mock endpoint is not implemented",
          requestId: "mock-endpoint-not-implemented",
        });
      });
    },
  };
}

export default defineConfig({
  base: "/ui/",
  plugins: [react(), mockPaymentsApi()],
  build: {
    outDir: "../internal/ui/dist",
    emptyOutDir: true,
    sourcemap: false,
  },
});
