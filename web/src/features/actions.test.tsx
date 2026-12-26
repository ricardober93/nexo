import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import { ApiProvider } from "../api/ApiProvider";
import { ApiClient } from "../api/client";
import { AuthContext, type AuthContextValue } from "../auth/auth-context";
import type { DashboardSession } from "../auth/session";
import { ReconciliationPage } from "./reconciliation/ReconciliationPage";
import { RiskPage } from "./risk/RiskPage";
import { WebhooksPage } from "./webhooks/WebhooksPage";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function sessionFor(role: "viewer" | "operator"): DashboardSession {
  return {
    token: "token",
    subject: role === "viewer" ? "viewer_1" : "operator_1",
    tenantId: "ten_dev",
    roles: [role],
    scopes: [],
    expiresAt: Date.now() + 3600_000,
  };
}

const authValue: AuthContextValue = {
  session: null,
  loginWithDevToken: async () => {},
  loginWithOidc: async () => {},
  completeOidc: async () => {},
  logout: () => {},
};

function renderWithSession(
  element: ReactNode,
  role: "viewer" | "operator",
  fetchImpl: typeof fetch,
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const session = sessionFor(role);
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter>
        <ApiProvider client={new ApiClient({ fetchImpl })}>
          <AuthContext.Provider value={{ ...authValue, session }}>
            {element}
          </AuthContext.Provider>
        </ApiProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

const openDiscrepancy = {
  id: "disc_1",
  run_id: "run_1",
  provider_id: "alpha-pay",
  payment_id: "pay_external_only",
  external_ref: "alpha_ref_1",
  internal_ref: "",
  type: "MISSING_INTERNAL",
  status: "OPEN",
  created_at: "2026-12-26T10:00:00Z",
};

const delivery = {
  id: "whd_1",
  endpoint_id: "whe_1",
  event_id: "evt_1",
  event_type: "payment.captured.v1",
  status: "DEAD",
  attempts: 3,
  next_attempt_at: "2026-12-26T10:00:00Z",
  last_status_code: 500,
  last_error: "destino caido",
  created_at: "2026-12-26T10:00:00Z",
};

const riskPolicy = {
  id: "rpol_1",
  version: 1,
  status: "ACTIVE",
  rules: [],
  created_at: "2026-12-26T10:00:00Z",
};

describe("acciones por rol", () => {
  it("un viewer no ve acciones de resolucion, replay ni revision de riesgo", async () => {
    const reconciliationFetch = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname.endsWith("/runs")) {
        return jsonResponse({ data: [], next_cursor: "" });
      }
      return jsonResponse({ data: [openDiscrepancy], next_cursor: "" });
    });
    const reconciliation = renderWithSession(
      <ReconciliationPage />,
      "viewer",
      reconciliationFetch,
    );
    expect(await screen.findByText("MISSING_INTERNAL")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Resolver discrepancia" }),
    ).not.toBeInTheDocument();
    reconciliation.unmount();

    const webhooksFetch = vi.fn<typeof fetch>(async () =>
      jsonResponse({ data: [delivery], next_cursor: "" }),
    );
    const webhooks = renderWithSession(
      <WebhooksPage />,
      "viewer",
      webhooksFetch,
    );
    expect(await screen.findByText("payment.captured.v1")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Reenviar entrega" }),
    ).not.toBeInTheDocument();
    webhooks.unmount();

    const riskFetch = vi.fn<typeof fetch>(async () =>
      jsonResponse({ data: [riskPolicy] }),
    );
    renderWithSession(<RiskPage />, "viewer", riskFetch);
    expect(await screen.findByText("Politica v1")).toBeInTheDocument();
    expect(
      screen.queryByRole("form", { name: "Revision de riesgo" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Registrar revision" }),
    ).not.toBeInTheDocument();
  });

  it("un operator resuelve una discrepancia y recibe confirmacion o error", async () => {
    const user = userEvent.setup();
    let resolveCalls = 0;
    const fetchImpl = vi.fn<typeof fetch>(async (input, init) => {
      const url = new URL(String(input), "http://localhost");
      const method = init?.method ?? "GET";
      if (method === "POST" && url.pathname.endsWith("/resolve")) {
        resolveCalls += 1;
        const body = JSON.parse(String(init?.body)) as {
          resolution: string;
          reason: string;
        };
        expect(body.resolution).toBe("MANUAL");
        expect(body.reason).toBe("Duplicado confirmado");
        if (resolveCalls === 1) {
          return jsonResponse(
            {
              type: "https://nexo.dev/problems/state-conflict",
              title: "Discrepancy conflict",
              status: 409,
              detail: "la discrepancia ya fue resuelta",
              code: "STATE_CONFLICT",
            },
            409,
          );
        }
        return jsonResponse({
          ...openDiscrepancy,
          status: "RESOLVED_MANUAL",
          resolution: "MANUAL",
          resolved_by: "operator_1",
          reason: "Duplicado confirmado",
          resolved_at: "2026-12-26T10:05:00Z",
        });
      }
      if (url.pathname.endsWith("/runs")) {
        return jsonResponse({ data: [], next_cursor: "" });
      }
      return jsonResponse({ data: [openDiscrepancy], next_cursor: "" });
    });
    renderWithSession(
      <ReconciliationPage />,
      "operator",
      fetchImpl,
    );

    await user.click(
      await screen.findByRole("button", { name: "Resolver discrepancia" }),
    );
    await user.type(
      screen.getByLabelText("Motivo (obligatorio)"),
      "Duplicado confirmado",
    );
    await user.click(
      screen.getByRole("button", { name: "Confirmar resolucion" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "la discrepancia ya fue resuelta",
    );

    await user.click(
      screen.getByRole("button", { name: "Confirmar resolucion" }),
    );
    expect(await screen.findByRole("status")).toHaveTextContent(
      "Discrepancia resuelta manualmente.",
    );
    expect(screen.getByRole("status")).toHaveTextContent("operator_1");
    expect(screen.getByRole("status")).toHaveTextContent(
      "Duplicado confirmado",
    );
  });

  it("un operator reenvia una entrega de webhook con motivo obligatorio", async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn<typeof fetch>(async (input, init) => {
      const url = new URL(String(input), "http://localhost");
      if ((init?.method ?? "GET") === "POST" && url.pathname.endsWith("/replay")) {
        const body = JSON.parse(String(init?.body)) as { reason: string };
        expect(body.reason).toBe("Destino recuperado");
        return jsonResponse({ ...delivery, status: "PENDING", attempts: 0 }, 202);
      }
      return jsonResponse({ data: [delivery], next_cursor: "" });
    });
    renderWithSession(<WebhooksPage />, "operator", fetchImpl);

    await user.click(
      await screen.findByRole("button", { name: "Reenviar entrega" }),
    );
    await user.type(
      screen.getByLabelText("Motivo (obligatorio)"),
      "Destino recuperado",
    );
    await user.click(
      screen.getByRole("button", { name: "Confirmar reenvio" }),
    );
    await waitFor(() =>
      expect(screen.getByRole("status")).toHaveTextContent(
        "reenviada en estado PENDING",
      ),
    );
  });

  it("un operator registra una revision de riesgo", async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn<typeof fetch>(async (input, init) => {
      const url = new URL(String(input), "http://localhost");
      if (
        (init?.method ?? "GET") === "POST" &&
        url.pathname.endsWith("/risk-review")
      ) {
        const body = JSON.parse(String(init?.body)) as {
          decision: string;
          reason: string;
        };
        expect(body.decision).toBe("APPROVE");
        expect(body.reason).toBe("Documentacion verificada");
        return jsonResponse({
          id: "pay_1",
          merchant_id: "mer_1",
          amount: { minor_units: 2500, currency: "EUR" },
          status: "CREATED",
          captured_amount: { minor_units: 0, currency: "EUR" },
          refunded_amount: { minor_units: 0, currency: "EUR" },
          reference: "order-1",
          version: 2,
          created_at: "2026-12-26T10:00:00Z",
          updated_at: "2026-12-26T10:01:00Z",
        });
      }
      return jsonResponse({ data: [riskPolicy] });
    });
    renderWithSession(<RiskPage />, "operator", fetchImpl);

    await screen.findByText("Politica v1");
    await user.type(screen.getByLabelText("Pago"), "pay_1");
    await user.type(
      screen.getByLabelText("Motivo (obligatorio)"),
      "Documentacion verificada",
    );
    await user.click(
      screen.getByRole("button", { name: "Registrar revision" }),
    );
    expect(await screen.findByRole("status")).toHaveTextContent(
      "Revision de riesgo registrada para pay_1",
    );
  });
});
