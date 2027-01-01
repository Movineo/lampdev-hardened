export type PaymentStatus =
  | "intent_created"
  | "push_requested"
  | "pending"
  | "verifying"
  | "unknown"
  | "needs_review"
  | "confirmed"
  | "confirmed_receipt_pending"
  | "failed";

export interface Payment {
  id: string;
  order_reference: string;
  amount_kes: number;
  msisdn_masked: string;
  status: PaymentStatus;
  checkout_request_id?: string;
  receipt_number?: string;
  created_at: string;
  result_code?: string;
  result_description?: string;
  demo_scenario?: string;
}

export interface PaymentListResponse {
  items: Payment[];
  next_cursor: string | null;
  total: number;
}

export interface PaymentListFilters {
  status?: string;
  q?: string;
  from?: string;
  to?: string;
  cursor?: string;
}

export interface PaymentDetailResponse {
  payment: Payment;
  history_hash: string;
  warning?: string;
}

export interface TimelineEvent {
  schema_version: number;
  sequence: number;
  recorded_at: string;
  type: string;
  payload: Record<string, unknown>;
  hash?: string;
}

export interface PaymentTimelineResponse {
  payment_id: string;
  history_hash: string;
  events: TimelineEvent[];
}

export interface SessionResponse {
  principal: string;
}

export interface ResolvePaymentRequest {
  decision: "confirm" | "fail" | "needs_review";
  reason: string;
  evidence_ref?: string;
}

export interface ReviewQueueItem {
  payment_id: string;
  status: PaymentStatus;
  reason: string;
  created_at: string;
}

export interface ReconciliationResponse {
  id: string;
  status: string;
  created_at?: string;
  report?: Record<string, unknown>;
}

export interface ReplayVerificationResponse {
  day: string;
  identical: boolean;
  current_hash: string;
  replayed_hash: string;
  divergent_payment_ids: string[];
}

export interface HealthResponse {
  poller_status: "running" | "stalled" | "unknown";
  last_callback_received?: string;
  token_cache_age_seconds?: number;
  queue_depth: number;
  unknown_count: number;
  stuck_count: number;
  review_queue_depth?: number;
}

export interface ResultCodeRule {
  code: string;
  classification: string;
  source: string;
  verified: boolean;
}

export interface PayguardApi {
  listPayments(filters: PaymentListFilters): Promise<PaymentListResponse>;
  getPayment(id: string): Promise<PaymentDetailResponse>;
  getTimeline(id: string): Promise<PaymentTimelineResponse>;
  getSession(): Promise<SessionResponse>;
  resolvePayment(
    id: string,
    resolution: ResolvePaymentRequest,
  ): Promise<PaymentDetailResponse>;
  getReviewQueue(): Promise<ReviewQueueItem[]>;
  createReconciliation(file: File, timeLayout?: string): Promise<ReconciliationResponse>;
  getReconciliation(id: string): Promise<ReconciliationResponse>;
  verifyReplay(day: string): Promise<ReplayVerificationResponse>;
  getHealth(): Promise<HealthResponse>;
  getResultCodes(): Promise<ResultCodeRule[]>;
}

export class ApiError extends Error {
  readonly status: number;
  readonly requestId?: string;

  constructor(message: string, status: number, requestId?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.requestId = requestId;
  }
}

export class HttpPayguardApi implements PayguardApi {
  constructor(
    private readonly token: () => string | null,
    private readonly onUnauthorized: () => void,
  ) {}

  async listPayments(
    filters: PaymentListFilters,
  ): Promise<PaymentListResponse> {
    const query = new URLSearchParams();
    for (const [key, value] of Object.entries(filters)) {
      if (value) query.set(key, value);
    }
    const suffix = query.size > 0 ? `?${query.toString()}` : "";
    return this.request<PaymentListResponse>(`/v1/payments${suffix}`);
  }

  getPayment(id: string): Promise<PaymentDetailResponse> {
    return this.request(`/v1/payments/${encodeURIComponent(id)}`);
  }

  getTimeline(id: string): Promise<PaymentTimelineResponse> {
    return this.request(`/v1/payments/${encodeURIComponent(id)}/timeline`);
  }

  getSession(): Promise<SessionResponse> {
    return this.request("/v1/session");
  }

  resolvePayment(
    id: string,
    resolution: ResolvePaymentRequest,
  ): Promise<PaymentDetailResponse> {
    return this.request(`/v1/payments/${encodeURIComponent(id)}/resolve`, {
      method: "POST",
      body: JSON.stringify(resolution),
    });
  }

  getReviewQueue(): Promise<ReviewQueueItem[]> {
    return this.request("/v1/review-queue");
  }

  createReconciliation(file: File, timeLayout = "2006-01-02 15:04:05"): Promise<ReconciliationResponse> {
    const form = new FormData();
    form.set("statement", file);
    form.set("time_layout", timeLayout);
    return this.request("/v1/reconciliations", {
      method: "POST",
      body: form,
    });
  }

  getReconciliation(id: string): Promise<ReconciliationResponse> {
    return this.request(`/v1/reconciliations/${encodeURIComponent(id)}`);
  }

  verifyReplay(day: string): Promise<ReplayVerificationResponse> {
    const query = new URLSearchParams({ day });
    return this.request(`/v1/replay/verify?${query}`);
  }

  getHealth(): Promise<HealthResponse> {
    return this.request("/v1/health");
  }

  getResultCodes(): Promise<ResultCodeRule[]> {
    return this.request("/v1/config/result-codes");
  }

  private async request<T>(
    path: string,
    init: RequestInit = {},
  ): Promise<T> {
    const token = this.token();
    if (!token) throw new ApiError("API access is locked", 401);

    const headers = new Headers(init.headers);
    headers.set("Accept", "application/json");
    headers.set("Authorization", `Bearer ${token}`);
    if (init.body && !(init.body instanceof FormData)) {
      headers.set("Content-Type", "application/json");
    }

    let response: Response;
    try {
      response = await fetch(path, { ...init, headers });
    } catch {
      throw new ApiError("Could not reach the Payguard API", 0);
    }
    if (response.status === 401) this.onUnauthorized();

    let payload: unknown;
    try {
      payload = await response.json();
    } catch {
      throw new ApiError(
        response.ok ? "The API returned invalid JSON" : response.statusText,
        response.status,
      );
    }

    if (!response.ok) {
      const body =
        typeof payload === "object" && payload !== null
          ? (payload as Record<string, unknown>)
          : {};
      const message =
        typeof body.error === "string"
          ? body.error
          : `Payguard API request failed (${response.status})`;
      const requestId =
        typeof body.requestId === "string"
          ? body.requestId
          : typeof body.request_id === "string"
            ? body.request_id
            : undefined;
      throw new ApiError(message, response.status, requestId);
    }
    return payload as T;
  }
}
