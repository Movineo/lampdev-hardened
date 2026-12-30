import react from "@vitejs/plugin-react";
import type { ServerResponse } from "node:http";
import type { Plugin } from "vite";
import { defineConfig } from "vite";
import { paymentFixtures } from "./src/data/fixtures";
import type { PaymentListResponse } from "./src/api";

const pageSize = 5;

function jsonResponse(
  response: ServerResponse,
  status: number,
  value: unknown,
): void {
  response.statusCode = status;
  response.setHeader("Content-Type", "application/json; charset=utf-8");
  response.end(JSON.stringify(value));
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

function mockPaymentsApi(): Plugin {
  return {
    name: "payguard-mock-payments-api",
    configureServer(server) {
      server.middlewares.use((request, response, next) => {
        const url = new URL(request.url ?? "/", "http://localhost");
        if (url.pathname !== "/v1/payments" || request.method !== "GET") {
          next();
          return;
        }

        if (
          request.headers.authorization !== "Bearer payguard-local-demo"
        ) {
          jsonResponse(response, 401, {
            error: "The local mock only accepts the Open local demo session",
            requestId: "mock-demo-session-required",
          });
          return;
        }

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

        const filtered = paymentFixtures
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
