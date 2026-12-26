import { expect, request, test } from "@playwright/test";

const apiUrl = process.env.E2E_API_PROXY_TARGET ?? "http://127.0.0.1:18090";
const simulatorUrl =
  process.env.E2E_SIMULATOR_URL ?? "http://127.0.0.1:18181";

test("a viewer investigates an UNKNOWN payment without actions", async ({
  page,
}) => {
  const api = await request.newContext({ baseURL: apiUrl });
  const simulator = await request.newContext({ baseURL: simulatorUrl });
  try {
    const tokenResp = await api.post("/_dev/tokens", {
      data: {
        tenant_id: "ten_dev",
        subject: "e2e-admin",
        roles: ["admin"],
      },
    });
    expect(tokenResp.ok()).toBeTruthy();
    const { token } = (await tokenResp.json()) as { token: string };
    const auth = { Authorization: `Bearer ${token}` };
    const suffix = Date.now();

    const faultResp = await simulator.post("/_simulator/alpha-pay/faults", {
      data: { operation: "AUTHORIZE", mode: "DROP_RESPONSE", remaining: 1 },
    });
    expect(faultResp.ok()).toBeTruthy();

    const createResp = await api.post("/v1/payments", {
      headers: { ...auth, "Idempotency-Key": `e2e-create-${suffix}` },
      data: {
        merchant_id: "mer_dev",
        amount: { minor_units: 12345, currency: "EUR" },
        reference: `e2e-unknown-${suffix}`,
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
    expect(authorizeResp.status()).toBe(202);
    const authorized = (await authorizeResp.json()) as { status: string };
    expect(authorized.status).toBe("UNKNOWN");

    await page.goto("/login");
    await page.getByLabel("Tenant").fill("ten_dev");
    await page.getByLabel("Usuario").fill("e2e-viewer");
    await page.getByLabel("Rol").selectOption("viewer");
    await page.getByRole("button", { name: "Entrar al sandbox" }).click();

    await expect(page).toHaveURL(/\/payments$/);
    await expect(
      page.getByText(
        "Entorno sandbox: los datos son simulados y no se procesa dinero real.",
      ),
    ).toBeVisible();

    await page.getByLabel("Estado").selectOption("UNKNOWN");
    await page.getByRole("button", { name: "Aplicar filtros" }).click();
    await expect(page).toHaveURL(/status=UNKNOWN/);

    await page.getByRole("link", { name: created.id }).click();
    await expect(page).toHaveURL(new RegExp(`/payments/${created.id}$`));
    await expect(page.getByRole("heading", { name: created.id })).toBeVisible();
    await expect(page.getByText("Linea de tiempo")).toBeVisible();
    await expect(page.getByText("Intentos")).toBeVisible();
    await expect(page.getByText("authorization_unknown")).toBeVisible();
    await expect(page.getByText("UNKNOWN_OUTCOME").first()).toBeVisible();
    await expect(
      page.getByText("El resultado del pago es incierto"),
    ).toBeVisible();

    await expect(
      page.getByRole("button", { name: /capturar|reembolsar|resolver/i }),
    ).toHaveCount(0);
  } finally {
    await simulator.delete("/_simulator/alpha-pay/faults/AUTHORIZE");
    await simulator.dispose();
    await api.dispose();
  }
});
