import { check, sleep } from "k6";
import http from "k6/http";
import { Counter, Trend } from "k6/metrics";

import {
  authorizePayment,
  capturePayment,
  createPayment,
  getPayment,
} from "../lib/client.ts";

const baseUrl = __ENV.API_URL || "http://127.0.0.1:28080";
const thinkTime = Number(__ENV.THINK_TIME || "0.5");

const responses200 = new Counter("responses_200");
const responses201 = new Counter("responses_201");
const responses202 = new Counter("responses_202");
const responses409 = new Counter("responses_409");
const asyncAccepted = new Counter("async_accepted");
const asyncCompleted = new Counter("async_completed");
const asyncCompletionTime = new Trend("async_completion_time", true);
const businessFlowTime = new Trend("business_flow_time", true);

http.setResponseCallback(http.expectedStatuses(200, 201, 202, 409));

export const options = {
  vus: Number(__ENV.VUS || "2"),
  duration: __ENV.DURATION || "15s",
  thresholds: {
    http_req_failed: ["rate<0.05"],
    http_req_duration: ["p(95)<2000", "p(99)<5000"],
    checks: ["rate>0.95"],
  },
};

function recordStatus(response) {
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

export function setup() {
  if (__ENV.TOKEN) {
    return { token: __ENV.TOKEN };
  }
  const response = http.post(
    `${baseUrl}/_dev/tokens`,
    JSON.stringify({
      tenant_id: __ENV.TENANT_ID || "ten_dev",
      merchant_id: __ENV.MERCHANT_ID || "mer_dev",
      subject: "k6-baseline",
      roles: ["admin"],
    }),
    { headers: { "Content-Type": "application/json" }, tags: { name: "devToken" } },
  );
  if (response.status !== 200) {
    throw new Error(`mint dev token failed: ${response.status} ${response.body}`);
  }
  return { token: response.json("token") };
}

function waitForSettledStatus(token, paymentId, targetStatuses, timeoutMs) {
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

export default function (data) {
  const token = data.token;
  const suffix = `${__VU}-${__ITER}-${Date.now()}`;
  const createKey = `k6-create-${suffix}`;
  const paymentPayload = {
    merchant_id: __ENV.MERCHANT_ID || "mer_dev",
    amount: { minor_units: 1250, currency: "EUR" },
    reference: `k6-baseline-${suffix}`,
  };
  const flowStart = Date.now();

  const created = createPayment(baseUrl, token, paymentPayload, createKey);
  recordStatus(created);
  const createdOk = check(created, { "create payment status 201": (r) => r.status === 201 });
  if (!createdOk) {
    return;
  }
  const paymentId = created.json("id");

  // Reusing an idempotency key with a different payload exercises the 409 path.
  const conflict = createPayment(
    baseUrl,
    token,
    { ...paymentPayload, reference: `${paymentPayload.reference}-conflict` },
    createKey,
  );
  recordStatus(conflict);
  check(conflict, { "idempotency conflict status 409": (r) => r.status === 409 });

  const authorizeKey = `k6-authorize-${suffix}`;
  let authorize = authorizePayment(baseUrl, token, paymentId, authorizeKey);
  recordStatus(authorize);
  check(authorize, {
    "authorize status 200 or 202": (r) => r.status === 200 || r.status === 202,
  });
  if (authorize.status === 202) {
    asyncAccepted.add(1);
    const settled = waitForSettledStatus(token, paymentId, ["AUTHORIZED"], 15000);
    if (settled.status === "AUTHORIZED") {
      asyncCompleted.add(1);
      asyncCompletionTime.add(settled.elapsedMs);
    }
  }

  const paymentAfterAuthorize = getPayment(baseUrl, token, paymentId);
  recordStatus(paymentAfterAuthorize);
  if (paymentAfterAuthorize.status === 200 && paymentAfterAuthorize.json("status") === "AUTHORIZED") {
    const capture = capturePayment(baseUrl, token, paymentId, `k6-capture-${suffix}`);
    recordStatus(capture);
    check(capture, {
      "capture status 200 or 202": (r) => r.status === 200 || r.status === 202,
    });
    if (capture.status === 202) {
      asyncAccepted.add(1);
      const settled = waitForSettledStatus(token, paymentId, ["CAPTURED"], 15000);
      if (settled.status === "CAPTURED") {
        asyncCompleted.add(1);
        asyncCompletionTime.add(settled.elapsedMs);
      }
    }
  }

  businessFlowTime.add(Date.now() - flowStart);
  sleep(thinkTime);
}
