import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

import { verifyWebhookSignature } from "../src/index.js";

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..", "..");
const repoRoot = resolve(packageRoot, "..", "..");

function readRepoFile(relativePath: string): string {
  return readFileSync(resolve(repoRoot, relativePath), "utf8");
}

test("SDK package version matches the changelog", () => {
  const pkg = JSON.parse(readRepoFile("sdk/typescript/package.json")) as {
    version: string;
    files?: string[];
  };
  const changelog = readRepoFile("sdk/typescript/CHANGELOG.md");
  assert.match(changelog, new RegExp(`## \\[${pkg.version.replaceAll(".", "\\.")}\\] - \\d{4}-\\d{2}-\\d{2}`));
  assert.match(changelog, /Semantic Versioning/);
  assert.match(changelog, /version mayor/);
  assert.ok(existsSync(resolve(repoRoot, "sdk/typescript/README.md")));
  assert.ok(pkg.files?.includes("CHANGELOG.md"));
  assert.ok(pkg.files?.includes("README.md"));
});

test("required developer guides exist and cover their key topics", () => {
  const guides: Record<string, string[]> = {
    "docs/guides/sandbox.md": ["/_dev/tokens", "X-API-Key", "scripts/run-sdk-example.swift", "alpha-pay", "minor_units"],
    "docs/guides/idempotency.md": ["Idempotency-Key", "IDEMPOTENCY_KEY_REUSED", "409", "5xx", "IdempotencyConflictError"],
    "docs/guides/errors.md": [
      "INVALID_REQUEST",
      "VALIDATION_ERROR",
      "UNAUTHORIZED",
      "FORBIDDEN",
      "NOT_FOUND",
      "IDEMPOTENCY_KEY_REUSED",
      "STATE_CONFLICT",
      "RISK_DENIED",
      "DESTINATION_NOT_ALLOWED",
      "RATE_LIMITED",
      "INTERNAL_ERROR",
      "NexoError",
      "IdempotencyConflictError",
      "ValidationError",
      "RateLimitError",
    ],
    "docs/guides/unknown-payments.md": ["202", "UNKNOWN", "GET /v1/payments/{id}", "STATE_CONFLICT", "Idempotency-Key"],
    "docs/guides/webhooks.md": [
      "Nexo-Event-Id",
      "Nexo-Event-Type",
      "Nexo-Timestamp",
      "Nexo-Signature",
      "verifyWebhookSignature",
    ],
  };
  for (const [path, required] of Object.entries(guides)) {
    const content = readRepoFile(path);
    assert.ok(content.length > 200, `${path} is unexpectedly short`);
    for (const needle of required) {
      assert.ok(content.includes(needle), `${path} must mention ${needle}`);
    }
  }
});

test("webhook guide test vector matches verifyWebhookSignature", () => {
  const guide = readRepoFile("docs/guides/webhooks.md");
  const match = guide.match(
    /const secret = "([^"]+)";\s*const timestamp = "([^"]+)";\s*const body = '([^']+)';\s*const signature = "([^"]+)";/,
  );
  assert.ok(match, "webhooks guide must include the shared test vector");
  const [, secret, timestamp, body, signature] = match;
  assert.ok(secret && timestamp && body && signature);
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body, now: 1700000010 }),
    true,
  );
  assert.equal(
    verifyWebhookSignature({ secret, timestamp, signature, body: `${body} `, now: 1700000010 }),
    false,
  );
});

test("capture example is referenced by the sandbox guide and uses the SDK", () => {
  const example = readRepoFile("examples/typescript/capture-payment.ts");
  for (const needle of [
    "NexoClient",
    "payments.create",
    "payments.authorize",
    "payments.get",
    "payments.capture",
  ]) {
    assert.ok(example.includes(needle), `capture example must use ${needle}`);
  }
  const sandboxGuide = readRepoFile("docs/guides/sandbox.md");
  assert.ok(sandboxGuide.includes("examples/typescript/capture-payment.ts"));
});
