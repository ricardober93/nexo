import { randomUUID } from "node:crypto";

import type { components } from "./generated/openapi.js";
import { errorFromResponse, fallbackProblem, parseRetryAfterSeconds, type Problem } from "./errors.js";

type Schemas = components["schemas"];

export type Money = Schemas["Money"];
export type Payment = Schemas["Payment"];
export type PaymentStatus = Schemas["PaymentStatus"];
export type CreatePaymentInput = Schemas["CreatePaymentRequest"];
export type CapturePaymentInput = Schemas["CapturePaymentRequest"];
export type RefundInput = Schemas["RefundPaymentRequest"];
export type Refund = Schemas["Refund"];
export type PaymentAttempt = Schemas["PaymentAttempt"];
export type LedgerEntry = Schemas["LedgerEntry"];
export type JournalEntry = LedgerEntry;
export type ReconciliationRun = Schemas["ReconciliationRun"];
export type ReconciliationDiscrepancy = Schemas["ReconciliationDiscrepancy"];
export type Discrepancy = ReconciliationDiscrepancy;
export type StartRunInput = Schemas["StartReconciliationRunRequest"];

export interface Page<T> {
  data: T[];
  next_cursor?: string;
}

export interface RequestOptions {
  /** Explicit Idempotency-Key. If omitted, the SDK generates one per logical operation. */
  idempotencyKey?: string;
  signal?: AbortSignal;
  headers?: Record<string, string>;
  /** Maximum retries for network errors or 5xx responses. Defaults to 2. */
  maxRetries?: number;
}

export interface ListAttemptsOptions extends RequestOptions {
  cursor?: string;
  limit?: number;
}

export interface LedgerQuery {
  account_id?: string;
  payment_id?: string;
  source_id?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
}

export interface DiscrepancyQuery {
  run_id?: string;
  provider_id?: string;
  type?: string;
  status?: string;
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
}

export interface NexoClientOptions {
  baseUrl: string;
  apiKey?: string;
  accessToken?: string;
  fetch?: typeof fetch;
  idempotencyKeyFactory?: () => string;
  maxRetries?: number;
}

interface RequestSpec {
  body?: unknown;
  query?: Record<string, unknown>;
  idempotent?: boolean;
  options?: RequestOptions;
}

const defaultMaxRetries = 2;
const retryBaseDelayMs = 50;

export class NexoClient {
  private readonly baseUrl: string;
  private readonly apiKey?: string;
  private readonly accessToken?: string;
  private readonly fetchImpl: typeof fetch;
  private readonly idempotencyKeyFactory: () => string;
  private readonly maxRetries: number;

  readonly payments: {
    create(input: CreatePaymentInput, opts?: RequestOptions): Promise<Payment>;
    get(id: string, opts?: RequestOptions): Promise<Payment>;
    authorize(id: string, opts?: RequestOptions): Promise<Payment>;
    capture(id: string, opts?: RequestOptions): Promise<Payment>;
    capture(id: string, input: CapturePaymentInput, opts?: RequestOptions): Promise<Payment>;
    cancel(id: string, opts?: RequestOptions): Promise<Payment>;
    refund(id: string, input: RefundInput, opts?: RequestOptions): Promise<Refund>;
    listAttempts(id: string, opts?: ListAttemptsOptions): Promise<Page<PaymentAttempt>>;
  };

  readonly ledger: {
    listEntries(query?: LedgerQuery, opts?: RequestOptions): Promise<Page<JournalEntry>>;
  };

  readonly reconciliation: {
    startRun(input: StartRunInput, opts?: RequestOptions): Promise<ReconciliationRun>;
    getRun(id: string, opts?: RequestOptions): Promise<ReconciliationRun>;
    listDiscrepancies(query?: DiscrepancyQuery, opts?: RequestOptions): Promise<Page<Discrepancy>>;
  };

  constructor(options: NexoClientOptions) {
    const baseUrl = options.baseUrl.trim().replace(/\/+$/, "");
    if (!baseUrl) {
      throw new TypeError("NexoClient requires a non-empty baseUrl");
    }
    this.baseUrl = baseUrl;
    this.apiKey = options.apiKey;
    this.accessToken = options.accessToken;
    this.fetchImpl = options.fetch ?? globalThis.fetch.bind(globalThis);
    this.idempotencyKeyFactory = options.idempotencyKeyFactory ?? (() => randomUUID());
    this.maxRetries = options.maxRetries ?? defaultMaxRetries;

    this.payments = {
      create: (input, opts) =>
        this.request<Payment>("POST", "/v1/payments", { body: input, idempotent: true, options: opts }),
      get: (id, opts) =>
        this.request<Payment>("GET", `/v1/payments/${encodeURIComponent(id)}`, { options: opts }),
      authorize: (id, opts) =>
        this.request<Payment>("POST", `/v1/payments/${encodeURIComponent(id)}/authorize`, {
          idempotent: true,
          options: opts,
        }),
      capture: (id: string, inputOrOptions?: CapturePaymentInput | RequestOptions, maybeOpts?: RequestOptions) => {
        const hasInput = inputOrOptions !== undefined && "amount" in inputOrOptions;
        const input = hasInput ? (inputOrOptions as CapturePaymentInput) : undefined;
        const opts = hasInput ? maybeOpts : (inputOrOptions as RequestOptions | undefined);
        return this.request<Payment>("POST", `/v1/payments/${encodeURIComponent(id)}/capture`, {
          body: input,
          idempotent: true,
          options: opts,
        });
      },
      cancel: (id, opts) =>
        this.request<Payment>("POST", `/v1/payments/${encodeURIComponent(id)}/cancel`, {
          idempotent: true,
          options: opts,
        }),
      refund: (id, input, opts) =>
        this.request<Refund>("POST", `/v1/payments/${encodeURIComponent(id)}/refunds`, {
          body: input,
          idempotent: true,
          options: opts,
        }),
      listAttempts: (id, opts) =>
        this.request<Page<PaymentAttempt>>("GET", `/v1/payments/${encodeURIComponent(id)}/attempts`, {
          query: { cursor: opts?.cursor, limit: opts?.limit },
          options: opts,
        }),
    };

    this.ledger = {
      listEntries: (query, opts) =>
        this.request<Page<JournalEntry>>("GET", "/v1/ledger/entries", {
          query: { ...query },
          options: opts,
        }),
    };

    this.reconciliation = {
      startRun: (input, opts) =>
        this.request<ReconciliationRun>("POST", "/v1/reconciliation/runs", {
          body: input,
          idempotent: true,
          options: opts,
        }),
      getRun: (id, opts) =>
        this.request<ReconciliationRun>("GET", `/v1/reconciliation/runs/${encodeURIComponent(id)}`, {
          options: opts,
        }),
      listDiscrepancies: (query, opts) =>
        this.request<Page<Discrepancy>>("GET", "/v1/reconciliation/discrepancies", {
          query: { ...query },
          options: opts,
        }),
    };
  }

  private async request<T>(method: string, path: string, spec: RequestSpec): Promise<T> {
    const opts = spec.options;
    const idempotencyKey =
      spec.idempotent === true ? (opts?.idempotencyKey ?? this.idempotencyKeyFactory()) : opts?.idempotencyKey;
    const maxRetries = opts?.maxRetries ?? this.maxRetries;
    const url = this.buildUrl(path, spec.query);
    const body = spec.body === undefined ? undefined : JSON.stringify(spec.body);

    for (let attempt = 1; ; attempt += 1) {
      const headers = new Headers();
      if (body !== undefined) {
        headers.set("Content-Type", "application/json");
      }
      if (this.accessToken) {
        headers.set("Authorization", `Bearer ${this.accessToken}`);
      }
      if (this.apiKey) {
        headers.set("X-API-Key", this.apiKey);
      }
      if (idempotencyKey) {
        headers.set("Idempotency-Key", idempotencyKey);
      }
      for (const [name, value] of Object.entries(opts?.headers ?? {})) {
        headers.set(name, value);
      }

      let response: Response;
      try {
        response = await this.fetchImpl(url, {
          method,
          headers,
          body,
          signal: opts?.signal,
        });
      } catch (error) {
        if (attempt <= maxRetries) {
          await delay(attempt);
          continue;
        }
        throw error;
      }

      const text = await response.text();
      if (response.status >= 500 && attempt <= maxRetries) {
        await delay(attempt);
        continue;
      }

      if (!response.ok) {
        const problem = parseProblem(text, response.status, response.statusText);
        throw errorFromResponse(
          response.status,
          problem,
          parseRetryAfterSeconds(response.headers.get("Retry-After")),
        );
      }

      if (response.status === 204 || text.trim() === "") {
        return undefined as T;
      }
      return JSON.parse(text) as T;
    }
  }

  private buildUrl(path: string, query?: Record<string, unknown>): string {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query ?? {})) {
      if (value === undefined || value === null) {
        continue;
      }
      params.set(key, String(value));
    }
    const qs = params.toString();
    return `${this.baseUrl}${path}${qs ? `?${qs}` : ""}`;
  }
}

function parseProblem(text: string, status: number, statusText: string): Problem {
  try {
    const raw = JSON.parse(text) as Partial<Problem>;
    if (raw && typeof raw === "object" && typeof raw.code === "string" && typeof raw.title === "string") {
      return {
        type: typeof raw.type === "string" ? raw.type : fallbackProblem(status, statusText).type,
        title: raw.title,
        status: typeof raw.status === "number" ? raw.status : status,
        detail: typeof raw.detail === "string" ? raw.detail : undefined,
        instance: typeof raw.instance === "string" ? raw.instance : undefined,
        code: raw.code,
      };
    }
  } catch {
    // Non-JSON error bodies are mapped to a generic Problem below.
  }
  return fallbackProblem(status, statusText);
}

function delay(attempt: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, retryBaseDelayMs * attempt);
  });
}
