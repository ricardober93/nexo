import { expect, request, test } from "@playwright/test";

const apiUrl = process.env.E2E_API_PROXY_TARGET ?? "http://127.0.0.1:18090";
const simulatorUrl =
  process.env.E2E_SIMULATOR_URL ?? "http://127.0.0.1:18181";

test("an operator resolves a discrepancy, sees an open breaker and balanced ledger postings", async ({
  page,
}) => {
  const api = await request.newContext({ baseURL: apiUrl });
  const simulator = await request.newContext({ baseURL: simulatorUrl });
  try {
    const tokenResp = await api.post("/_dev/tokens", {
      data: { tenant_id: "ten_dev", subject: "e2e-admin", roles: ["admin"] },
    });
    expect(tokenResp.ok()).toBeTruthy();
    const { token } = (await tokenResp.json()) as { token: string };
    const auth = { Authorization: `Bearer ${token}` };
    const suffix = Date.now();

    // 1. Captured payment to generate balanced ledger postings.
    const createResp = await api.post("/v1/payments", {
      headers: { ...auth, "Idempotency-Key": `e2e-captured-${suffix}` },
      data: {
        merchant_id: "mer_dev",
        amount: { minor_units: 25000, currency: "EUR" },
        reference: `e2e-captured-${suffix}`,
      },
    });
    expect(createResp.status()).toBe(201);
    const created = (await createResp.json()) as { id: string };
    const authorizeResp = await api.post(
      `/v1/payments/${created.id}/authorize`,
      {
        headers: { ...auth, "Idempotency-Key": `e2e-auth-${suffix}` },
      },
    );
    expect(authorizeResp.status()).toBe(200);
    const captureResp = await api.post(
      `/v1/payments/${created.id}/capture`,
      { headers: auth },
    );
    expect(captureResp.status()).toBe(200);
    expect(((await captureResp.json()) as { status: string }).status).toBe(
      "CAPTURED",
    );

    // 2. External-only operation to produce an OPEN discrepancy.
    const externalPaymentID = `pay_external_${suffix}`;
    const externalResp = await simulator.post(
      "/_simulator/alpha-pay/operations/authorize",
      {
        data: {
          idempotency_key: `e2e-external-${suffix}`,
          payment_id: externalPaymentID,
          amount: { minor_units: 70000, currency: "EUR" },
        },
      },
    );
    expect(externalResp.ok()).toBeTruthy();

    const periodStart = new Date(Date.now() - 3600_000).toISOString();
    const periodEnd = new Date(Date.now() + 3600_000).toISOString();
    const runResp = await api.post("/v1/reconciliation/runs", {
      headers: auth,
      data: {
        provider_id: "alpha-pay",
        period_start: periodStart,
        period_end: periodEnd,
      },
    });
    expect(runResp.status()).toBe(202);
    const run = (await runResp.json()) as { id: string };

    let discrepancyId = "";
    await expect
      .poll(
        async () => {
          const runStatusResp = await api.get(
            `/v1/reconciliation/runs/${run.id}`,
            { headers: auth },
          );
          const runStatus = (await runStatusResp.json()) as { status: string };
          if (runStatus.status !== "COMPLETED") {
            return "";
          }
          const discrepanciesResp = await api.get(
            `/v1/reconciliation/discrepancies?run_id=${run.id}&status=OPEN`,
            { headers: auth },
          );
          const payload = (await discrepanciesResp.json()) as {
            data: Array<{ id: string; external_ref?: string }>;
          };
          const found = payload.data.find((item) =>
            (item.external_ref ?? "").includes(`e2e-external-${suffix}`),
          );
          discrepancyId = found?.id ?? "";
          return discrepancyId;
        },
        { timeout: 20_000 },
      )
      .not.toBe("");

    // 3. Trigger the alpha-pay circuit breaker with consecutive failures.
    const faultResp = await simulator.post("/_simulator/alpha-pay/faults", {
      data: { operation: "AUTHORIZE", mode: "UNAVAILABLE", remaining: 10 },
    });
    expect(faultResp.ok()).toBeTruthy();
    for (let i = 0; i < 5; i++) {
      const failedCreate = await api.post("/v1/payments", {
        headers: {
          ...auth,
          "Idempotency-Key": `e2e-breaker-create-${suffix}-${i}`,
        },
        data: {
          merchant_id: "mer_dev",
          amount: { minor_units: 1000, currency: "EUR" },
          reference: `e2e-breaker-${suffix}-${i}`,
        },
      });
      expect(failedCreate.status()).toBe(201);
      const failedPayment = (await failedCreate.json()) as { id: string };
      await api.post(`/v1/payments/${failedPayment.id}/authorize`, {
        headers: {
          ...auth,
          "Idempotency-Key": `e2e-breaker-auth-${suffix}-${i}`,
        },
      });
    }

    // 4. Login as operator and verify ledger, providers and reconciliation.
    await page.goto("/login");
    await page.getByLabel("Tenant").fill("ten_dev");
    await page.getByLabel("Usuario").fill("e2e-operator");
    await page.getByLabel("Rol").selectOption("operator");
    await page.getByRole("button", { name: "Entrar al sandbox" }).click();
    await expect(page).toHaveURL(/\/payments$/);

    await page.getByRole("link", { name: "Ledger" }).click();
    await expect(page.getByRole("heading", { name: "Ledger" })).toBeVisible();
    await page.getByLabel("Pago").fill(created.id);
    await page.getByRole("button", { name: "Aplicar filtros" }).click();
    await expect(page.getByText("Balanceado").first()).toBeVisible();
    await expect(page.getByRole("cell", { name: "DEBIT" }).first()).toBeVisible();
    await expect(page.getByRole("cell", { name: "CREDIT" }).first()).toBeVisible();

    await page.getByRole("link", { name: "Proveedores" }).click();
    const providerCard = page.locator('[data-provider-id="alpha-pay"]');
    await expect(providerCard).toBeVisible();
    await expect(providerCard).toHaveAttribute("data-breaker-state", "OPEN", {
      timeout: 10_000,
    });
    await expect(providerCard).toContainText("Circuit breaker abierto");

    await page.getByRole("link", { name: "Conciliacion" }).click();
    const row = page.locator(`[data-discrepancy-id="${discrepancyId}"]`);
    await expect(row).toBeVisible();
    await row.getByRole("button", { name: "Resolver discrepancia" }).click();
    await page
      .getByLabel("Motivo (obligatorio)")
      .fill("Duplicado de prueba e2e");
    await page
      .getByRole("button", { name: "Confirmar resolucion" })
      .click();
    const confirmation = page
      .locator("#main-content")
      .getByRole("status");
    await expect(confirmation).toContainText(
      "Discrepancia resuelta manualmente.",
    );
    await expect(confirmation).toContainText("e2e-operator");
    await expect(confirmation).toContainText("Duplicado de prueba e2e");
  } finally {
    await simulator.delete("/_simulator/alpha-pay/faults/AUTHORIZE");
    await simulator.dispose();
    await api.dispose();
  }
});
