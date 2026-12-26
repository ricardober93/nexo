import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { dirname, resolve } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import {
  IdempotencyConflictError,
  NexoClient,
  RateLimitError,
  ValidationError,
  type Payment,
} from "../src/index.js";

const sandboxEnabled = process.env.NEXO_SDK_SANDBOX === "1";
const baseUrl = process.env.NEXO_SDK_BASE_URL ?? "";
const accessToken = process.env.NEXO_SDK_ACCESS_TOKEN ?? "";
const merchantID = process.env.NEXO_SDK_MERCHANT_ID ?? "";

function sandboxClient(fetchImpl?: typeof fetch): NexoClient {
  return new NexoClient({ baseUrl, accessToken, fetch: fetchImpl });
}

test(
  "sandbox: creates, authorizes, fetches and captures a payment",
  { skip: !sandboxEnabled },
  async () => {
    const client = sandboxClient();
    const payment = await client.payments.create({
      merchant_id: merchantID,
      amount: { minor_units: 2500, currency: "EUR" },
      reference: `sdk-e2e-${randomUUID()}`,
    });
    assert.equal(payment.status, "CREATED");

    const authorized = await client.payments.authorize(payment.id);
    assert.equal(authorized.status, "AUTHORIZED");

    const fetched = await client.payments.get(payment.id);
    assert.equal(fetched.status, "AUTHORIZED");

    const captured = await client.payments.capture(payment.id);
    assert.equal(captured.status, "CAPTURED");
    assert.equal(captured.captured_amount.minor_units, 2500);

    const attempts = await client.payments.listAttempts(payment.id);
    assert.ok(attempts.data.some((attempt) => attempt.operation === "AUTHORIZE"));
    assert.ok(attempts.data.some((attempt) => attempt.operation === "CAPTURE"));

    const entries = await client.ledger.listEntries({ payment_id: payment.id });
    assert.ok(entries.data.length >= 1);
    assert.ok(entries.data.every((entry) => entry.payment_id === payment.id));
  },
);

test(
  "sandbox: generated key is reused after a network failure and the API replays the payment",
  { skip: !sandboxEnabled },
  async () => {
    const realFetch = globalThis.fetch.bind(globalThis);
    const keys: Array<string | null> = [];
    let calls = 0;
    const flakyFetch: typeof fetch = async (input, init) => {
      calls += 1;
      keys.push(new Headers(init?.headers).get("Idempotency-Key"));
      const response = await realFetch(input, init);
      if (calls === 1) {
        await response.text();
        throw new TypeError("simulated network drop after request");
      }
      return response;
    };

    const client = sandboxClient(flakyFetch);
    const payment = await client.payments.create({
      merchant_id: merchantID,
      amount: { minor_units: 1200, currency: "EUR" },
      reference: `sdk-retry-${randomUUID()}`,
    });

    assert.equal(calls, 2);
    assert.ok(keys[0]);
    assert.equal(keys[0], keys[1]);
    assert.equal(payment.status, "CREATED");
  },
);

test(
  "sandbox: 409 and 422 raise typed errors",
  { skip: !sandboxEnabled },
  async () => {
    const client = sandboxClient();
    const key = `sdk-conflict-${randomUUID()}`;
    const first = await client.payments.create(
      {
        merchant_id: merchantID,
        amount: { minor_units: 500, currency: "EUR" },
        reference: `sdk-conflict-a-${randomUUID()}`,
      },
      { idempotencyKey: key },
    );
    assert.equal(first.status, "CREATED");

    await assert.rejects(
      () =>
        client.payments.create(
          {
            merchant_id: merchantID,
            amount: { minor_units: 600, currency: "EUR" },
            reference: `sdk-conflict-b-${randomUUID()}`,
          },
          { idempotencyKey: key },
        ),
      (error: unknown) => {
        assert.ok(error instanceof IdempotencyConflictError);
        assert.equal(error.status, 409);
        assert.equal(error.problem.code, "IDEMPOTENCY_KEY_REUSED");
        return true;
      },
    );

    await assert.rejects(
      () =>
        client.payments.create({
          merchant_id: merchantID,
          amount: { minor_units: -1, currency: "EUR" },
        }),
      (error: unknown) => {
        assert.ok(error instanceof ValidationError);
        assert.equal(error.status, 422);
        assert.equal(error.problem.code, "VALIDATION_ERROR");
        return true;
      },
    );
  },
);

test(
  "sandbox: 429 exposes Retry-After",
  {
    skip:
      !sandboxEnabled ||
      !process.env.NEXO_SDK_RATE_LIMIT_BASE_URL ||
      !process.env.NEXO_SDK_RATE_LIMIT_ACCESS_TOKEN,
  },
  async () => {
    const client = new NexoClient({
      baseUrl: process.env.NEXO_SDK_RATE_LIMIT_BASE_URL ?? "",
      accessToken: process.env.NEXO_SDK_RATE_LIMIT_ACCESS_TOKEN ?? "",
    });
    const payment: Payment = await client.payments.create({
      merchant_id: merchantID,
      amount: { minor_units: 100, currency: "EUR" },
      reference: `sdk-rate-${randomUUID()}`,
    });
    await assert.rejects(
      () => client.payments.get(payment.id),
      (error: unknown) => {
        assert.ok(error instanceof RateLimitError);
        assert.equal(error.status, 429);
        assert.ok(error.retryAfterSeconds >= 1);
        assert.equal(error.problem.code, "RATE_LIMITED");
        return true;
      },
    );
  },
);

test(
  "sandbox: capture-payment example completes against the sandbox",
  { skip: !sandboxEnabled },
  async () => {
    const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..", "..");
    const result = spawnSync(process.execPath, ["dist-examples/capture-payment.js"], {
      cwd: packageRoot,
      env: {
        ...process.env,
        NEXO_BASE_URL: baseUrl,
        NEXO_ACCESS_TOKEN: accessToken,
        NEXO_MERCHANT_ID: merchantID,
      },
      encoding: "utf8",
    });
    assert.equal(result.status, 0, `example failed: ${result.stderr}\n${result.stdout}`);
    assert.match(result.stdout, /CAPTURED/);
  },
);
