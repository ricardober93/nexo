import assert from "node:assert/strict";
import { test } from "node:test";

import {
  IdempotencyConflictError,
  NexoClient,
  RateLimitError,
  ValidationError,
  type Payment,
} from "../src/index.js";

const payment: Payment = {
  id: "pay_01",
  merchant_id: "mer_01",
  amount: { minor_units: 2500, currency: "EUR" },
  status: "CREATED",
  captured_amount: { minor_units: 0, currency: "EUR" },
  refunded_amount: { minor_units: 0, currency: "EUR" },
  reference: "order-1",
  version: 1,
  created_at: "2026-12-26T10:00:00Z",
  updated_at: "2026-12-26T10:00:00Z",
};

function jsonResponse(body: unknown, status = 200, headers: Record<string, string> = {}): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json", ...headers },
  });
}

function problemResponse(status: number, code: string, title = "Error", headers: Record<string, string> = {}): Response {
  return new Response(
    JSON.stringify({
      type: `https://nexo.dev/problems/${code.toLowerCase().replaceAll("_", "-")}`,
      title,
      status,
      detail: `${title} detail`,
      instance: "/v1/payments",
      code,
    }),
    { status, headers: { "Content-Type": "application/problem+json", ...headers } },
  );
}

test("create generates an Idempotency-Key and reuses it on a network retry", async () => {
  const seenKeys: Array<string | null> = [];
  let calls = 0;
  const mockFetch: typeof fetch = async (_input, init) => {
    calls += 1;
    seenKeys.push(new Headers(init?.headers).get("Idempotency-Key"));
    if (calls === 1) {
      throw new TypeError("simulated network error");
    }
    return jsonResponse(payment, 201, { Location: "/v1/payments/pay_01" });
  };

  const client = new NexoClient({
    baseUrl: "http://sandbox.test",
    accessToken: "token-1",
    fetch: mockFetch,
    idempotencyKeyFactory: () => "generated-key-1",
  });

  const created = await client.payments.create({
    merchant_id: "mer_01",
    amount: { minor_units: 2500, currency: "EUR" },
    reference: "order-1",
  });

  assert.equal(created.id, "pay_01");
  assert.equal(calls, 2);
  assert.deepEqual(seenKeys, ["generated-key-1", "generated-key-1"]);
});

test("two logical operations receive different generated keys", async () => {
  const seenKeys: Array<string | null> = [];
  let call = 0;
  const mockFetch: typeof fetch = async (_input, init) => {
    call += 1;
    seenKeys.push(new Headers(init?.headers).get("Idempotency-Key"));
    if (call === 1) {
      throw new TypeError("simulated network error");
    }
    return jsonResponse(payment, 201);
  };

  const client = new NexoClient({ baseUrl: "http://sandbox.test", accessToken: "token-1", fetch: mockFetch });
  await client.payments.create({ merchant_id: "mer_01", amount: { minor_units: 100, currency: "EUR" } });
  await client.payments.create({ merchant_id: "mer_01", amount: { minor_units: 100, currency: "EUR" } });

  assert.equal(seenKeys.length, 3);
  assert.ok(seenKeys[0]);
  assert.equal(seenKeys[0], seenKeys[1]);
  assert.ok(seenKeys[2]);
  assert.notEqual(seenKeys[0], seenKeys[2]);
});

test("5xx is retried with the same key and then succeeds", async () => {
  const seenKeys: Array<string | null> = [];
  let calls = 0;
  const mockFetch: typeof fetch = async (_input, init) => {
    calls += 1;
    seenKeys.push(new Headers(init?.headers).get("Idempotency-Key"));
    if (calls === 1) {
      return new Response("temporary failure", { status: 503 });
    }
    return jsonResponse(payment, 200);
  };

  const client = new NexoClient({
    baseUrl: "http://sandbox.test",
    apiKey: "nexo_sk_test_secret",
    fetch: mockFetch,
    idempotencyKeyFactory: () => "key-5xx",
  });

  const authorized = await client.payments.authorize("pay_01");
  assert.equal(authorized.id, "pay_01");
  assert.equal(calls, 2);
  assert.deepEqual(seenKeys, ["key-5xx", "key-5xx"]);
});

test("409 IDEMPOTENCY_KEY_REUSED throws IdempotencyConflictError without retrying", async () => {
  let calls = 0;
  const mockFetch: typeof fetch = async () => {
    calls += 1;
    return problemResponse(409, "IDEMPOTENCY_KEY_REUSED", "Idempotency key reused");
  };
  const client = new NexoClient({ baseUrl: "http://sandbox.test", accessToken: "token-1", fetch: mockFetch });

  await assert.rejects(
    () => client.payments.create({ merchant_id: "mer_01", amount: { minor_units: 100, currency: "EUR" } }),
    (error: unknown) => {
      assert.ok(error instanceof IdempotencyConflictError);
      assert.equal(error.status, 409);
      assert.equal(error.problem.code, "IDEMPOTENCY_KEY_REUSED");
      assert.equal(error.problem.type, "https://nexo.dev/problems/idempotency-key-reused");
      return true;
    },
  );
  assert.equal(calls, 1);
});

test("422 throws ValidationError without retrying", async () => {
  let calls = 0;
  const mockFetch: typeof fetch = async () => {
    calls += 1;
    return problemResponse(422, "VALIDATION_ERROR", "Validation failed");
  };
  const client = new NexoClient({ baseUrl: "http://sandbox.test", accessToken: "token-1", fetch: mockFetch });

  await assert.rejects(
    () => client.payments.create({ merchant_id: "mer_01", amount: { minor_units: -1, currency: "EUR" } }),
    (error: unknown) => {
      assert.ok(error instanceof ValidationError);
      assert.equal(error.status, 422);
      assert.equal(error.problem.code, "VALIDATION_ERROR");
      return true;
    },
  );
  assert.equal(calls, 1);
});

test("429 exposes Retry-After seconds and does not retry automatically", async () => {
  let calls = 0;
  const mockFetch: typeof fetch = async () => {
    calls += 1;
    return problemResponse(429, "RATE_LIMITED", "Too many requests", { "Retry-After": "7" });
  };
  const client = new NexoClient({ baseUrl: "http://sandbox.test", accessToken: "token-1", fetch: mockFetch });

  await assert.rejects(
    () => client.payments.get("pay_01"),
    (error: unknown) => {
      assert.ok(error instanceof RateLimitError);
      assert.equal(error.status, 429);
      assert.equal(error.retryAfterSeconds, 7);
      assert.equal(error.problem.code, "RATE_LIMITED");
      return true;
    },
  );
  assert.equal(calls, 1);
});

test("reconciliation and refund methods use documented paths, bodies and keys", async () => {
  const requests: Array<{ url: string; method: string; key: string | null; body: string | null }> = [];
  const mockFetch: typeof fetch = async (input, init) => {
    const url = String(input);
    const headers = new Headers(init?.headers);
    requests.push({
      url,
      method: init?.method ?? "GET",
      key: headers.get("Idempotency-Key"),
      body: typeof init?.body === "string" ? init.body : null,
    });
    if (url.includes("/discrepancies")) {
      return jsonResponse({ data: [] }, 200);
    }
    if (url.includes("/refunds")) {
      return jsonResponse(
        {
          id: "ref_01",
          payment_id: "pay_01",
          provider_id: "stub",
          amount: { minor_units: 100, currency: "EUR" },
          reserved_amount: { minor_units: 100, currency: "EUR" },
          status: "PENDING",
          reason: "test",
          created_at: "2026-12-26T10:00:00Z",
          updated_at: "2026-12-26T10:00:00Z",
        },
        201,
      );
    }
    return jsonResponse(
      {
        id: "run_01",
        provider_id: "stub",
        period_start: "2026-12-26T00:00:00Z",
        period_end: "2026-12-26T01:00:00Z",
        status: "PENDING",
        checked: 0,
        matched: 0,
        discrepancy_count: 0,
        created_at: "2026-12-26T10:00:00Z",
      },
      url.endsWith("/runs") ? 202 : 200,
    );
  };
  const client = new NexoClient({
    baseUrl: "http://sandbox.test",
    accessToken: "token-1",
    fetch: mockFetch,
    idempotencyKeyFactory: () => "generated-key",
  });

  const run = await client.reconciliation.startRun({
    provider_id: "stub",
    period_start: "2026-12-26T00:00:00Z",
    period_end: "2026-12-26T01:00:00Z",
  });
  const fetched = await client.reconciliation.getRun(run.id);
  const discrepancies = await client.reconciliation.listDiscrepancies({ run_id: run.id, status: "OPEN", limit: 5 });
  const refund = await client.payments.refund("pay_01", {
    amount: { minor_units: 100, currency: "EUR" },
    reason: "test",
  });

  assert.equal(fetched.id, "run_01");
  assert.deepEqual(discrepancies.data, []);
  assert.equal(refund.id, "ref_01");
  assert.equal(requests[0]?.url, "http://sandbox.test/v1/reconciliation/runs");
  assert.equal(requests[0]?.method, "POST");
  assert.equal(requests[0]?.key, "generated-key");
  assert.match(requests[0]?.body ?? "", /"provider_id":"stub"/);
  assert.equal(requests[1]?.url, "http://sandbox.test/v1/reconciliation/runs/run_01");
  assert.equal(requests[1]?.method, "GET");
  assert.equal(requests[1]?.key, null);
  assert.equal(
    requests[2]?.url,
    "http://sandbox.test/v1/reconciliation/discrepancies?run_id=run_01&status=OPEN&limit=5",
  );
  assert.equal(requests[3]?.url, "http://sandbox.test/v1/payments/pay_01/refunds");
  assert.equal(requests[3]?.method, "POST");
  assert.equal(requests[3]?.key, "generated-key");
  assert.match(requests[3]?.body ?? "", /"reason":"test"/);
});

test("sends auth headers, JSON body and query parameters", async () => {
  const requests: Array<{ url: string; init?: RequestInit }> = [];
  const mockFetch: typeof fetch = async (input, init) => {
    requests.push({ url: String(input), init });
    return jsonResponse({ data: [], next_cursor: "next-1" }, 200);
  };
  const client = new NexoClient({
    baseUrl: "http://sandbox.test/",
    apiKey: "nexo_sk_test_secret",
    accessToken: "token-1",
    fetch: mockFetch,
  });

  const page = await client.ledger.listEntries({ payment_id: "pay_01", limit: 10, cursor: "abc" });
  assert.equal(page.next_cursor, "next-1");
  assert.equal(requests.length, 1);
  const first = requests[0];
  assert.ok(first);
  assert.equal(first.url, "http://sandbox.test/v1/ledger/entries?payment_id=pay_01&limit=10&cursor=abc");
  const headers = new Headers(first.init?.headers);
  assert.equal(headers.get("Authorization"), "Bearer token-1");
  assert.equal(headers.get("X-API-Key"), "nexo_sk_test_secret");
  assert.equal(headers.get("Idempotency-Key"), null);
});
