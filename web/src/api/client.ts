import type { components } from "./types";

type ApiPayment = components["schemas"]["Payment"];
type ApiPaymentAttempt = components["schemas"]["PaymentAttempt"];
type ApiStatusTransition = components["schemas"]["StatusTransition"];
type ApiProviderOperation = components["schemas"]["ProviderOperation"];
type ApiLedgerEntry = components["schemas"]["LedgerEntry"];
type ApiLedgerEntriesPage = components["schemas"]["LedgerEntriesPage"];
type ApiRoutingDecision = components["schemas"]["RoutingDecision"];
type ApiPaymentTimeline = components["schemas"]["PaymentTimeline"];
type ApiPaymentsPage = components["schemas"]["PaymentsPage"];
type ApiReconciliationRun = components["schemas"]["ReconciliationRun"];
type ApiReconciliationDiscrepancy =
  components["schemas"]["ReconciliationDiscrepancy"];
type ApiReconciliationRunsPage =
  components["schemas"]["ReconciliationRunsPage"];
type ApiReconciliationDiscrepanciesPage =
  components["schemas"]["ReconciliationDiscrepanciesPage"];
type ApiProviderHealth = components["schemas"]["ProviderHealth"];
type ApiRiskPolicy = components["schemas"]["RiskPolicy"];
type ApiRiskRule = components["schemas"]["RiskRule"];
type ApiWebhookDelivery = components["schemas"]["WebhookDelivery"];
type ApiWebhookDeliveriesPage =
  components["schemas"]["WebhookDeliveriesPage"];

export type PaymentStatus = components["schemas"]["PaymentStatus"];

export interface Money {
  minorUnits: number;
  currency: string;
}

export interface Payment {
  id: string;
  merchantId: string;
  amount: Money;
  status: PaymentStatus;
  capturedAmount: Money;
  refundedAmount: Money;
  reference: string;
  version: number;
  createdAt: string;
  updatedAt: string;
}

export interface PaymentAttempt {
  id: string;
  paymentId: string;
  providerId: string;
  operation: string;
  status: string;
  providerReference?: string;
  failureClass?: string;
  createdAt: string;
  updatedAt: string;
}

export interface StatusTransition {
  id: string;
  paymentId: string;
  attemptId?: string;
  fromStatus?: string;
  toStatus: PaymentStatus;
  reason: string;
  occurredAt: string;
}

export interface ProviderOperation {
  id: string;
  paymentId: string;
  attemptId: string;
  providerId: string;
  type: string;
  state: string;
  providerReference?: string;
  errorClass?: string;
  startedAt: string;
  finishedAt?: string;
}

export interface LedgerPosting {
  accountId: string;
  direction: "DEBIT" | "CREDIT";
  amount: Money;
}

export interface LedgerEntry {
  id: string;
  paymentId: string;
  currency: string;
  sourceType: string;
  sourceId: string;
  reversalOf: string;
  description: string;
  postings: LedgerPosting[];
  createdAt: string;
}

export interface WebhookDelivery {
  id: string;
  endpointId: string;
  eventId: string;
  eventType: string;
  status: string;
  attempts: number;
  nextAttemptAt: string;
  lastStatusCode: number;
  lastError?: string;
  createdAt: string;
  deliveredAt?: string;
}

export interface RoutingExclusion {
  providerId: string;
  reason: string;
}

export interface RoutingDecision {
  operation: string;
  providerId: string;
  policyId: string;
  policyVersion: number;
  ranked: string[];
  excluded: RoutingExclusion[];
  explanation: string;
}

export interface PaymentTimeline {
  transitions: StatusTransition[];
  attempts: PaymentAttempt[];
  providerOperations: ProviderOperation[];
  ledgerEntries: LedgerEntry[];
  webhookDeliveries: WebhookDelivery[];
  routingDecision?: RoutingDecision;
}

export interface PaymentFilters {
  status?: PaymentStatus;
  merchantId?: string;
  createdFrom?: string;
  createdTo?: string;
}

export interface PaymentsPage {
  items: Payment[];
  nextCursor?: string;
}

export interface Page<T> {
  items: T[];
  nextCursor?: string;
}

export interface ReconciliationRun {
  id: string;
  providerId: string;
  periodStart: string;
  periodEnd: string;
  status: string;
  checked: number;
  matched: number;
  discrepancyCount: number;
  error?: string;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
}

export interface ReconciliationDiscrepancy {
  id: string;
  runId: string;
  providerId: string;
  paymentId?: string;
  externalRef: string;
  internalRef: string;
  type: string;
  status: string;
  resolution?: string;
  resolvedBy?: string;
  reason?: string;
  createdAt: string;
  resolvedAt?: string;
}

export interface ProviderHealth {
  providerId: string;
  healthy: boolean;
  breakerState: string;
  reason: string;
  successRate: number;
  latencyP95Ms: number;
  metricsDefaulted?: boolean;
}

export interface RiskRule {
  id: string;
  type: string;
  threshold?: number;
  windowSeconds?: number;
  merchantId?: string;
}

export interface RiskPolicy {
  id: string;
  version: number;
  status: string;
  rules: RiskRule[];
  createdAt: string;
  activatedAt?: string;
}

export interface ApiProblem {
  type: string;
  title: string;
  status: number;
  detail: string;
  code: string;
  instance?: string;
}

export class ApiProblemError extends Error {
  readonly status: number;
  readonly code: string;
  readonly problem: ApiProblem;
  readonly retryAfterSeconds?: number;

  constructor(problem: ApiProblem, retryAfterSeconds?: number) {
    super(problem.detail || problem.title);
    this.name = "ApiProblemError";
    this.status = problem.status;
    this.code = problem.code;
    this.problem = problem;
    this.retryAfterSeconds = retryAfterSeconds;
  }
}

export interface ApiClientOptions {
  baseUrl?: string;
  getToken?: () => string | null;
  fetchImpl?: typeof fetch;
}

function toMoney(money: { minor_units: number; currency: string }): Money {
  return { minorUnits: money.minor_units, currency: money.currency };
}

function toPayment(payment: ApiPayment): Payment {
  return {
    id: payment.id,
    merchantId: payment.merchant_id,
    amount: toMoney(payment.amount),
    status: payment.status,
    capturedAmount: toMoney(payment.captured_amount),
    refundedAmount: toMoney(payment.refunded_amount),
    reference: payment.reference,
    version: payment.version,
    createdAt: payment.created_at,
    updatedAt: payment.updated_at,
  };
}

function toAttempt(attempt: ApiPaymentAttempt): PaymentAttempt {
  return {
    id: attempt.id,
    paymentId: attempt.payment_id,
    providerId: attempt.provider_id,
    operation: attempt.operation,
    status: attempt.status,
    providerReference: attempt.provider_reference,
    failureClass: attempt.failure_class,
    createdAt: attempt.created_at,
    updatedAt: attempt.updated_at,
  };
}

function toTransition(transition: ApiStatusTransition): StatusTransition {
  return {
    id: transition.id,
    paymentId: transition.payment_id,
    attemptId: transition.attempt_id,
    fromStatus: transition.from_status,
    toStatus: transition.to_status,
    reason: transition.reason,
    occurredAt: transition.occurred_at,
  };
}

function toProviderOperation(operation: ApiProviderOperation): ProviderOperation {
  return {
    id: operation.id,
    paymentId: operation.payment_id,
    attemptId: operation.attempt_id,
    providerId: operation.provider_id,
    type: operation.type,
    state: operation.state,
    providerReference: operation.provider_reference,
    errorClass: operation.error_class,
    startedAt: operation.started_at,
    finishedAt: operation.finished_at,
  };
}

function toLedgerEntry(entry: ApiLedgerEntry): LedgerEntry {
  return {
    id: entry.id,
    paymentId: entry.payment_id,
    currency: entry.currency,
    sourceType: entry.source_type,
    sourceId: entry.source_id,
    reversalOf: entry.reversal_of,
    description: entry.description,
    postings: entry.postings.map((posting) => ({
      accountId: posting.account_id,
      direction: posting.direction,
      amount: toMoney(posting.amount),
    })),
    createdAt: entry.created_at,
  };
}

function toWebhookDelivery(delivery: ApiWebhookDelivery): WebhookDelivery {
  return {
    id: delivery.id,
    endpointId: delivery.endpoint_id,
    eventId: delivery.event_id,
    eventType: delivery.event_type,
    status: delivery.status,
    attempts: delivery.attempts,
    nextAttemptAt: delivery.next_attempt_at,
    lastStatusCode: delivery.last_status_code,
    lastError: delivery.last_error,
    createdAt: delivery.created_at,
    deliveredAt: delivery.delivered_at,
  };
}

function toRoutingDecision(
  decision: ApiRoutingDecision,
): RoutingDecision {
  return {
    operation: decision.operation,
    providerId: decision.provider_id,
    policyId: decision.policy_id,
    policyVersion: decision.policy_version,
    ranked: decision.ranked,
    excluded: decision.excluded.map((item) => ({
      providerId: item.ProviderID,
      reason: item.Reason,
    })),
    explanation: decision.explanation,
  };
}

function toTimeline(timeline: ApiPaymentTimeline): PaymentTimeline {
  return {
    transitions: timeline.transitions.map(toTransition),
    attempts: timeline.attempts.map(toAttempt),
    providerOperations: timeline.provider_operations.map(toProviderOperation),
    ledgerEntries: timeline.ledger_entries.map(toLedgerEntry),
    webhookDeliveries: timeline.webhook_deliveries.map(toWebhookDelivery),
    routingDecision: timeline.routing_decision
      ? toRoutingDecision(timeline.routing_decision)
      : undefined,
  };
}

function toReconciliationRun(run: ApiReconciliationRun): ReconciliationRun {
  return {
    id: run.id,
    providerId: run.provider_id,
    periodStart: run.period_start,
    periodEnd: run.period_end,
    status: run.status,
    checked: run.checked,
    matched: run.matched,
    discrepancyCount: run.discrepancy_count,
    error: run.error,
    createdAt: run.created_at,
    startedAt: run.started_at,
    finishedAt: run.finished_at,
  };
}

function toDiscrepancy(
  item: ApiReconciliationDiscrepancy,
): ReconciliationDiscrepancy {
  return {
    id: item.id,
    runId: item.run_id,
    providerId: item.provider_id,
    paymentId: item.payment_id,
    externalRef: item.external_ref,
    internalRef: item.internal_ref,
    type: item.type,
    status: item.status,
    resolution: item.resolution,
    resolvedBy: item.resolved_by,
    reason: item.reason,
    createdAt: item.created_at,
    resolvedAt: item.resolved_at,
  };
}

function toProviderHealth(item: ApiProviderHealth): ProviderHealth {
  return {
    providerId: item.provider_id,
    healthy: item.healthy,
    breakerState: item.breaker_state,
    reason: item.reason,
    successRate: item.success_rate,
    latencyP95Ms: item.latency_p95_ms,
    metricsDefaulted: item.metrics_defaulted,
  };
}

function toRiskRule(rule: ApiRiskRule): RiskRule {
  return {
    id: rule.id,
    type: rule.type,
    threshold: rule.threshold,
    windowSeconds: rule.window_seconds,
    merchantId: rule.merchant_id,
  };
}

function toRiskPolicy(policy: ApiRiskPolicy): RiskPolicy {
  return {
    id: policy.id,
    version: policy.version,
    status: policy.status,
    rules: policy.rules.map(toRiskRule),
    createdAt: policy.created_at,
    activatedAt: policy.activated_at,
  };
}

function parseRetryAfter(value: string | null): number | undefined {
  if (!value) {
    return undefined;
  }
  const parsed = Number(value);
  return Number.isFinite(parsed) && parsed >= 0 ? parsed : undefined;
}

export class ApiClient {
  private readonly baseUrl: string;
  private readonly getToken: () => string | null;
  private readonly fetchImpl: typeof fetch;

  constructor(options: ApiClientOptions = {}) {
    this.baseUrl = (options.baseUrl ?? "").replace(/\/$/, "");
    this.getToken = options.getToken ?? (() => null);
    this.fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis);
  }

  async listPayments(
    filters: PaymentFilters = {},
    cursor?: string,
    limit = 20,
  ): Promise<PaymentsPage> {
    const params = new URLSearchParams();
    if (filters.status) {
      params.set("status", filters.status);
    }
    if (filters.merchantId) {
      params.set("merchant_id", filters.merchantId);
    }
    if (filters.createdFrom) {
      params.set("created_from", filters.createdFrom);
    }
    if (filters.createdTo) {
      params.set("created_to", filters.createdTo);
    }
    if (cursor) {
      params.set("cursor", cursor);
    }
    params.set("limit", String(limit));
    const page = await this.request<ApiPaymentsPage>(
      `/v1/payments?${params.toString()}`,
    );
    return {
      items: page.data.map(toPayment),
      nextCursor: page.next_cursor,
    };
  }

  async getPayment(id: string): Promise<Payment> {
    const payment = await this.request<ApiPayment>(
      `/v1/payments/${encodeURIComponent(id)}`,
    );
    return toPayment(payment);
  }

  async getPaymentTimeline(id: string): Promise<PaymentTimeline> {
    const timeline = await this.request<ApiPaymentTimeline>(
      `/v1/payments/${encodeURIComponent(id)}/timeline`,
    );
    return toTimeline(timeline);
  }

  async listLedgerEntries(
    query: {
      paymentId?: string;
      accountId?: string;
      cursor?: string;
      limit?: number;
    } = {},
  ): Promise<Page<LedgerEntry>> {
    const params = new URLSearchParams();
    if (query.paymentId) {
      params.set("payment_id", query.paymentId);
    }
    if (query.accountId) {
      params.set("account_id", query.accountId);
    }
    if (query.cursor) {
      params.set("cursor", query.cursor);
    }
    params.set("limit", String(query.limit ?? 20));
    const page = await this.request<ApiLedgerEntriesPage>(
      `/v1/ledger/entries?${params.toString()}`,
    );
    return {
      items: page.data.map(toLedgerEntry),
      nextCursor: page.next_cursor,
    };
  }

  async listReconciliationRuns(
    query: {
      providerId?: string;
      status?: string;
      cursor?: string;
      limit?: number;
    } = {},
  ): Promise<Page<ReconciliationRun>> {
    const params = new URLSearchParams();
    if (query.providerId) {
      params.set("provider_id", query.providerId);
    }
    if (query.status) {
      params.set("status", query.status);
    }
    if (query.cursor) {
      params.set("cursor", query.cursor);
    }
    params.set("limit", String(query.limit ?? 20));
    const page = await this.request<ApiReconciliationRunsPage>(
      `/v1/reconciliation/runs?${params.toString()}`,
    );
    return {
      items: page.data.map(toReconciliationRun),
      nextCursor: page.next_cursor,
    };
  }

  async getReconciliationRun(id: string): Promise<ReconciliationRun> {
    const run = await this.request<ApiReconciliationRun>(
      `/v1/reconciliation/runs/${encodeURIComponent(id)}`,
    );
    return toReconciliationRun(run);
  }

  async listDiscrepancies(
    query: {
      runId?: string;
      providerId?: string;
      type?: string;
      status?: string;
      cursor?: string;
      limit?: number;
    } = {},
  ): Promise<Page<ReconciliationDiscrepancy>> {
    const params = new URLSearchParams();
    if (query.runId) {
      params.set("run_id", query.runId);
    }
    if (query.providerId) {
      params.set("provider_id", query.providerId);
    }
    if (query.type) {
      params.set("type", query.type);
    }
    if (query.status) {
      params.set("status", query.status);
    }
    if (query.cursor) {
      params.set("cursor", query.cursor);
    }
    params.set("limit", String(query.limit ?? 20));
    const page = await this.request<ApiReconciliationDiscrepanciesPage>(
      `/v1/reconciliation/discrepancies?${params.toString()}`,
    );
    return {
      items: page.data.map(toDiscrepancy),
      nextCursor: page.next_cursor,
    };
  }

  async resolveDiscrepancy(
    id: string,
    input: { resolution?: string; reason: string },
  ): Promise<ReconciliationDiscrepancy> {
    const item = await this.request<ApiReconciliationDiscrepancy>(
      `/v1/reconciliation/discrepancies/${encodeURIComponent(id)}/resolve`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          resolution: input.resolution || "MANUAL",
          reason: input.reason,
        }),
      },
    );
    return toDiscrepancy(item);
  }

  async listProvidersHealth(): Promise<ProviderHealth[]> {
    const items = await this.request<ApiProviderHealth[]>(
      "/v1/providers/health",
    );
    return items.map(toProviderHealth);
  }

  async listWebhookDeliveries(
    query: {
      endpointId?: string;
      status?: string;
      cursor?: string;
      limit?: number;
    } = {},
  ): Promise<Page<WebhookDelivery>> {
    const params = new URLSearchParams();
    if (query.endpointId) {
      params.set("endpoint_id", query.endpointId);
    }
    if (query.status) {
      params.set("status", query.status);
    }
    if (query.cursor) {
      params.set("cursor", query.cursor);
    }
    params.set("limit", String(query.limit ?? 20));
    const page = await this.request<ApiWebhookDeliveriesPage>(
      `/v1/webhooks/deliveries?${params.toString()}`,
    );
    return {
      items: page.data.map(toWebhookDelivery),
      nextCursor: page.next_cursor,
    };
  }

  async replayWebhookDelivery(
    id: string,
    reason: string,
  ): Promise<WebhookDelivery> {
    const delivery = await this.request<ApiWebhookDelivery>(
      `/v1/webhooks/deliveries/${encodeURIComponent(id)}/replay`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ reason }),
      },
    );
    return toWebhookDelivery(delivery);
  }

  async listRiskPolicies(status?: string): Promise<RiskPolicy[]> {
    const params = new URLSearchParams();
    if (status) {
      params.set("status", status);
    }
    const query = params.toString();
    const payload = await this.request<{ data: ApiRiskPolicy[] }>(
      `/v1/risk/policies${query ? `?${query}` : ""}`,
    );
    return payload.data.map(toRiskPolicy);
  }

  async reviewRisk(
    paymentId: string,
    input: { decision: "APPROVE" | "REJECT"; reason: string },
  ): Promise<Payment> {
    const payment = await this.request<ApiPayment>(
      `/v1/payments/${encodeURIComponent(paymentId)}/risk-review`,
      {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(input),
      },
    );
    return toPayment(payment);
  }

  private async request<T>(path: string, init?: RequestInit): Promise<T> {
    const headers = new Headers(init?.headers);
    headers.set("Accept", "application/json");
    const token = this.getToken();
    if (token) {
      headers.set("Authorization", `Bearer ${token}`);
    }
    const response = await this.fetchImpl(`${this.baseUrl}${path}`, {
      ...init,
      headers,
    });
    if (!response.ok) {
      let problem: ApiProblem = {
        type: "about:blank",
        title: response.statusText || "Request failed",
        status: response.status,
        detail: `HTTP ${response.status}`,
        code: "HTTP_ERROR",
      };
      try {
        const body = (await response.json()) as Partial<ApiProblem>;
        problem = {
          type: body.type ?? problem.type,
          title: body.title ?? problem.title,
          status: body.status ?? problem.status,
          detail: body.detail ?? problem.detail,
          code: body.code ?? problem.code,
          instance: body.instance,
        };
      } catch {
        // Keep the HTTP fallback when the error body is not JSON.
      }
      throw new ApiProblemError(
        problem,
        parseRetryAfter(response.headers.get("Retry-After")),
      );
    }
    return (await response.json()) as T;
  }
}
