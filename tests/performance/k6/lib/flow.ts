import { check, sleep } from "k6";
import exec from "k6/execution";
import http from "k6/http";
import { Counter, Trend } from "k6/metrics";

import {
  authorizePayment,
  capturePayment,
  createPayment,
  getPayment,
} from "./client.ts";

export const responses200 = new Counter("responses_200");
export const responses201 = new Counter("responses_201");
export const responses202 = new Counter("responses_202");
export const responses409 = new Counter("responses_409");
export const asyncAccepted = new Counter("async_accepted");
export const asyncCompleted = new Counter("async_completed");
export const asyncCompletionTime = new Trend("async_completion_time", true);
export const businessFlowTime = new Trend("business_flow_time", true);
export const degradationVUs = new Trend("degradation_vus", false);

export function configureResponseCallback(): void {
  http.setResponseCallback(http.expectedStatuses(200, 201, 202, 409));
}

function recordDegradation(response: http.Response): void {
  if (response.status >= 500 || response.status === 429 || response.timings.duration > 2000) {
    degradationVUs.add(exec.instance.vusActive);
  }
}

export function recordStatus(response: http.Response): void {
  recordDegradation(response);
  if (response.status === 200) {
    responses200.add(1);
  } else if (response.status === 201) {
    responses201.add(1);
  } else if (response.status === 202) {
    responses202.add(1);
  } else if (response.status === 409) {
    responses409.add(1);
  }
}

export function mintToken(baseUrl: string, subject: string): string {
  if (__ENV.TOKEN) {
    return __ENV.TOKEN;
  }
  const response = http.post(
    `${baseUrl}/_dev/tokens`,
    JSON.stringify({
      tenant_id: __ENV.TENANT_ID || "ten_dev",
      merchant_id: __ENV.MERCHANT_ID || "mer_dev",
      subject,
      roles: ["admin"],
    }),
    { headers: { "Content-Type": "application/json" }, tags: { name: "devToken" } },
  );
  if (response.status !== 200) {
    throw new Error(`mint dev token failed: ${response.status} ${response.body}`);
  }
  return response.json("token");
}

function waitForSettledStatus(
  baseUrl: string,
  token: string,
  paymentId: string,
  targetStatuses: string[],
  timeoutMs: number,
): { status: string; elapsedMs: number } {
  const started = Date.now();
  const deadline = started + timeoutMs;
  let lastStatus = "";
  while (Date.now() < deadline) {
    const response = getPayment(baseUrl, token, paymentId);
    if (response.status === 200) {
      lastStatus = response.json("status");
      if (targetStatuses.includes(lastStatus)) {
        return { status: lastStatus, elapsedMs: Date.now() - started };
      }
      if (["FAILED", "CANCELED", "REFUNDED", "PARTIALLY_REFUNDED"].includes(lastStatus)) {
        return { status: lastStatus, elapsedMs: Date.now() - started };
      }
    }
    sleep(0.1);
  }
  return { status: lastStatus, elapsedMs: Date.now() - started };
}

export function runPaymentFlow(
  baseUrl: string,
  token: string,
  scenario: string,
  thinkTime: number,
): void {
  const suffix = `${__VU}-${__ITER}-${Date.now()}`;
  const createKey = `k6-create-${scenario}-${suffix}`;
  const paymentPayload = {
    merchant_id: __ENV.MERCHANT_ID || "mer_dev",
    amount: { minor_units: 1250, currency: "EUR" },
    reference: `k6-${scenario}-${suffix}`,
  };
  const flowStart = Date.now();

  const created = createPayment(baseUrl, token, paymentPayload, createKey);
  recordStatus(created);
  const createdOk = check(created, { "create payment status 201": (r) => r.status === 201 });
  if (!createdOk) {
    sleep(thinkTime);
    return;
  }
  const paymentId = created.json("id");

  const conflict = createPayment(
    baseUrl,
    token,
    { ...paymentPayload, reference: `${paymentPayload.reference}-conflict` },
    createKey,
  );
  recordStatus(conflict);
  check(conflict, { "idempotency conflict status 409": (r) => r.status === 409 });

  const authorizeKey = `k6-authorize-${scenario}-${suffix}`;
  const authorize = authorizePayment(baseUrl, token, paymentId, authorizeKey);
  recordStatus(authorize);
  check(authorize, {
    "authorize status 200 or 202": (r) => r.status === 200 || r.status === 202,
  });
  if (authorize.status === 202) {
    asyncAccepted.add(1);
    const settled = waitForSettledStatus(baseUrl, token, paymentId, ["AUTHORIZED"], 15000);
    if (settled.status === "AUTHORIZED") {
      asyncCompleted.add(1);
      asyncCompletionTime.add(settled.elapsedMs);
    }
  }

  const paymentAfterAuthorize = getPayment(baseUrl, token, paymentId);
  recordStatus(paymentAfterAuthorize);
  if (paymentAfterAuthorize.status === 200 && paymentAfterAuthorize.json("status") === "AUTHORIZED") {
    const capture = capturePayment(baseUrl, token, paymentId, `k6-capture-${scenario}-${suffix}`);
    recordStatus(capture);
    check(capture, {
      "capture status 200 or 202": (r) => r.status === 200 || r.status === 202,
    });
    if (capture.status === 202) {
      asyncAccepted.add(1);
      const settled = waitForSettledStatus(baseUrl, token, paymentId, ["CAPTURED"], 15000);
      if (settled.status === "CAPTURED") {
        asyncCompleted.add(1);
        asyncCompletionTime.add(settled.elapsedMs);
      }
    }
  }

  businessFlowTime.add(Date.now() - flowStart);
  sleep(thinkTime);
}
