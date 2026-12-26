import { NexoClient } from "@nexo/sandbox-sdk";

async function main(): Promise<void> {
  const baseUrl = process.env.NEXO_BASE_URL ?? "http://localhost:8080";
  const accessToken = process.env.NEXO_ACCESS_TOKEN;
  const apiKey = process.env.NEXO_API_KEY;
  const merchantID = process.env.NEXO_MERCHANT_ID;
  if (!merchantID) {
    throw new Error("NEXO_MERCHANT_ID is required");
  }
  if (!accessToken && !apiKey) {
    throw new Error("Set NEXO_ACCESS_TOKEN (dev/OIDC JWT) or NEXO_API_KEY (merchant API key)");
  }
  const minorUnits = Number.parseInt(process.env.NEXO_AMOUNT_MINOR ?? "2500", 10);
  if (!Number.isInteger(minorUnits) || minorUnits <= 0) {
    throw new Error("NEXO_AMOUNT_MINOR must be a positive integer");
  }
  const currency = process.env.NEXO_CURRENCY ?? "EUR";

  const client = new NexoClient({ baseUrl, accessToken, apiKey });
  const reference = process.env.NEXO_REFERENCE ?? `sdk-example-${Date.now()}`;

  const created = await client.payments.create({
    merchant_id: merchantID,
    amount: { minor_units: minorUnits, currency },
    reference,
  });
  console.log(`created ${created.id} status=${created.status}`);

  const authorized = await client.payments.authorize(created.id);
  console.log(`authorized ${authorized.id} status=${authorized.status}`);

  const fetched = await client.payments.get(created.id);
  console.log(`fetched ${fetched.id} status=${fetched.status}`);

  if (fetched.status !== "AUTHORIZED") {
    throw new Error(`expected AUTHORIZED before capture, got ${fetched.status}`);
  }
  const captured = await client.payments.capture(fetched.id);
  console.log(`captured ${captured.id} status=${captured.status}`);
  if (captured.status !== "CAPTURED") {
    throw new Error(`expected CAPTURED after capture, got ${captured.status}`);
  }
}

main().catch((error: unknown) => {
  console.error(error);
  process.exitCode = 1;
});
