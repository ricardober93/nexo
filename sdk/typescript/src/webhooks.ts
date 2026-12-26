import { createHmac, timingSafeEqual } from "node:crypto";

export interface VerifyWebhookSignatureInput {
  secret: string;
  timestamp: string;
  signature: string;
  body: string;
  /** Maximum accepted clock skew in seconds. Defaults to 300. */
  toleranceSeconds?: number;
  /** Current time in Unix seconds. Defaults to Math.floor(Date.now() / 1000). */
  now?: number;
}

interface ParsedSignature {
  timestamp?: string;
  v1?: string;
}

function parseSignatureHeader(header: string): ParsedSignature {
  const trimmed = header.trim();
  if (!trimmed) {
    return {};
  }
  if (!trimmed.includes("=")) {
    return { v1: trimmed };
  }
  const parsed: ParsedSignature = {};
  for (const part of trimmed.split(",")) {
    const separator = part.indexOf("=");
    if (separator <= 0) {
      continue;
    }
    const key = part.slice(0, separator).trim();
    const value = part.slice(separator + 1).trim();
    if (key === "t" && parsed.timestamp === undefined) {
      parsed.timestamp = value;
    } else if (key === "v1" && parsed.v1 === undefined) {
      parsed.v1 = value;
    }
  }
  return parsed;
}

/**
 * Verifies a Nexo webhook delivery using the Nexo-Timestamp and Nexo-Signature
 * headers. The signature is HMAC-SHA256 over "<timestamp>.<raw body>".
 */
export function verifyWebhookSignature(input: VerifyWebhookSignatureInput): boolean {
  if (!input.secret || !input.timestamp || !input.signature) {
    return false;
  }
  if (!/^\d+$/.test(input.timestamp)) {
    return false;
  }
  const parsed = parseSignatureHeader(input.signature);
  if (!parsed.v1) {
    return false;
  }
  if (parsed.timestamp !== undefined && parsed.timestamp !== input.timestamp) {
    return false;
  }
  const timestamp = Number(input.timestamp);
  if (!Number.isSafeInteger(timestamp) || timestamp <= 0) {
    return false;
  }
  const toleranceSeconds = input.toleranceSeconds ?? 300;
  if (!Number.isFinite(toleranceSeconds) || toleranceSeconds < 0) {
    return false;
  }
  const now = input.now ?? Math.floor(Date.now() / 1000);
  if (!Number.isFinite(now)) {
    return false;
  }
  if (Math.abs(Math.floor(now) - timestamp) > toleranceSeconds) {
    return false;
  }
  const expected = createHmac("sha256", input.secret).update(`${input.timestamp}.${input.body}`).digest("hex");
  const expectedBuffer = Buffer.from(expected, "utf8");
  const actualBuffer = Buffer.from(parsed.v1.toLowerCase(), "utf8");
  if (expectedBuffer.length !== actualBuffer.length) {
    return false;
  }
  return timingSafeEqual(expectedBuffer, actualBuffer);
}
