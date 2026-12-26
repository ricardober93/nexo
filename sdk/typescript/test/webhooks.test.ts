import assert from "node:assert/strict";
import { test } from "node:test";

import { verifyWebhookSignature } from "../src/index.js";

const secret = "whsec_sandbox_ejemplo";
const timestamp = "1700000000";
const body = '{"id":"evt_01","type":"payment.captured.v1"}';
const signature =
  "t=1700000000,v1=fe7695f5bf3bc0b32cb05a640b588e0925f99693a4be83bce43d4511323a8737";

test("accepts a valid webhook delivery", () => {
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body, now: 1700000010 }),
    true,
  );
});

test("accepts a raw v1 signature without the t prefix", () => {
  assert.equal(
    verifyWebhookSignature({
      secret,
      timestamp,
      signature: "fe7695f5bf3bc0b32cb05a640b588e0925f99693a4be83bce43d4511323a8737",
      body,
      now: 1700000000,
    }),
    true,
  );
});

test("rejects a tampered body", () => {
  assert.equal(
    verifyWebhookSignature({
      secret,
      timestamp,
      signature,
      body: '{"id":"evt_01","type":"payment.refunded.v1"}',
      now: 1700000010,
    }),
    false,
  );
});

test("rejects an old or future timestamp outside tolerance", () => {
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body, toleranceSeconds: 300, now: 1700000301 }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body, toleranceSeconds: 300, now: 1699999699 }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body, toleranceSeconds: 300, now: 1700000300 }),
    true,
  );
});

test("rejects a signature with a different timestamp or secret", () => {
  const mismatched = signature.replace("t=1700000000", "t=1700000001");
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature: mismatched, body, now: 1700000010 }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({ secret: "whsec_otro", timestamp, signature, body, now: 1700000010 }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature: "not-a-signature", body, now: 1700000010 }),
    false,
  );
});
