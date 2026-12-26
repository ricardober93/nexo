import http from "k6/http";

export interface Money {
  minor_units: number;
  currency: string;
}

export interface CreatePaymentPayload {
  merchant_id: string;
  amount: Money;
  reference: string;
}

function headers(token: string, idempotencyKey?: string): Record<string, string> {
  const values: Record<string, string> = {
    Authorization: `Bearer ${token}`,
    "Content-Type": "application/json",
  };
  if (idempotencyKey) {
    values["Idempotency-Key"] = idempotencyKey;
  }
  return values;
}

export function createPayment(
  baseUrl: string,
  token: string,
  payload: CreatePaymentPayload,
  idempotencyKey: string,
): http.Response {
  return http.post(`${baseUrl}/v1/payments`, JSON.stringify(payload), {
    headers: headers(token, idempotencyKey),
    tags: { name: "createPayment" },
  });
}

export function authorizePayment(
  baseUrl: string,
  token: string,
  id: string,
  idempotencyKey: string,
): http.Response {
  return http.post(
    `${baseUrl}/v1/payments/${encodeURIComponent(id)}/authorize`,
    null,
    {
      headers: headers(token, idempotencyKey),
      tags: { name: "authorizePayment" },
    },
  );
}

export function capturePayment(
  baseUrl: string,
  token: string,
  id: string,
  idempotencyKey: string,
): http.Response {
  return http.post(
    `${baseUrl}/v1/payments/${encodeURIComponent(id)}/capture`,
    null,
    {
      headers: headers(token, idempotencyKey),
      tags: { name: "capturePayment" },
    },
  );
}

export function getPayment(
  baseUrl: string,
  token: string,
  id: string,
): http.Response {
  return http.get(`${baseUrl}/v1/payments/${encodeURIComponent(id)}`, {
    headers: headers(token),
    tags: { name: "getPayment" },
  });
}
