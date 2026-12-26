import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import { ApiProvider } from "../../api/ApiProvider";
import { ApiClient } from "../../api/client";
import { PendingStatusBadge } from "../../components/PendingStatusBadge";
import { PaymentDetailPage } from "./PaymentDetailPage";
import { PaymentsPage } from "./PaymentsPage";

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const payment = {
  id: "pay_unknown_1",
  merchant_id: "mer_1",
  amount: { minor_units: 2500, currency: "EUR" },
  status: "UNKNOWN",
  captured_amount: { minor_units: 0, currency: "EUR" },
  refunded_amount: { minor_units: 0, currency: "EUR" },
  reference: "order-unknown",
  version: 2,
  created_at: "2026-12-26T10:00:00Z",
  updated_at: "2026-12-26T10:01:00Z",
};

function renderPaymentsPage(fetchImpl: typeof fetch, initialEntry = "/payments") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const client = new ApiClient({ fetchImpl });
  return render(
    <QueryClientProvider client={queryClient}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <ApiProvider client={client}>
          <Routes>
            <Route path="/payments" element={<PaymentsPage />} />
            <Route path="/payments/:id" element={<div>detalle</div>} />
          </Routes>
        </ApiProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("PaymentsPage", () => {
  it("sends the selected filters as query parameters", async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn<typeof fetch>(async () =>
      jsonResponse({ data: [], next_cursor: "" }),
    );
    renderPaymentsPage(fetchImpl);

    await waitFor(() => expect(fetchImpl).toHaveBeenCalledTimes(1));

    await user.selectOptions(screen.getByLabelText("Estado"), "UNKNOWN");
    await user.type(screen.getByLabelText("Comercio"), "mer_1");
    await user.type(
      screen.getByLabelText("Creado desde (RFC 3339)"),
      "2026-12-26T00:00:00Z",
    );
    await user.type(
      screen.getByLabelText("Creado hasta (RFC 3339)"),
      "2026-12-27T00:00:00Z",
    );
    await user.click(screen.getByRole("button", { name: "Aplicar filtros" }));

    await waitFor(() => expect(fetchImpl).toHaveBeenCalledTimes(2));
    const url = new URL(String(fetchImpl.mock.calls[1]?.[0]), "http://localhost");
    expect(url.pathname).toBe("/v1/payments");
    expect(url.searchParams.get("status")).toBe("UNKNOWN");
    expect(url.searchParams.get("merchant_id")).toBe("mer_1");
    expect(url.searchParams.get("created_from")).toBe("2026-12-26T00:00:00Z");
    expect(url.searchParams.get("created_to")).toBe("2026-12-27T00:00:00Z");
    expect(url.searchParams.get("limit")).toBe("20");
  });

  it("shows an empty state with an action to clear filters", async () => {
    const user = userEvent.setup();
    const fetchImpl = vi.fn<typeof fetch>(async () =>
      jsonResponse({ data: [], next_cursor: "" }),
    );
    renderPaymentsPage(fetchImpl, "/payments?status=UNKNOWN");

    expect(
      await screen.findByText("No hay pagos para los filtros seleccionados"),
    ).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Limpiar filtros" }));

    await waitFor(() => expect(fetchImpl).toHaveBeenCalledTimes(2));
    const url = new URL(String(fetchImpl.mock.calls[1]?.[0]), "http://localhost");
    expect(url.searchParams.get("status")).toBeNull();
    expect(url.searchParams.get("merchant_id")).toBeNull();
  });

  it("shows an error state with a retry action", async () => {
    const user = userEvent.setup();
    const fetchImpl = vi
      .fn<typeof fetch>()
      .mockResolvedValueOnce(
        jsonResponse(
          {
            type: "https://nexo.dev/problems/internal-error",
            title: "Internal server error",
            status: 500,
            detail: "fallo temporal",
            code: "INTERNAL_ERROR",
          },
          500,
        ),
      )
      .mockResolvedValueOnce(
        jsonResponse({ data: [payment], next_cursor: "" }),
      );
    renderPaymentsPage(fetchImpl);

    expect(await screen.findByRole("alert")).toHaveTextContent("fallo temporal");
    await user.click(screen.getByRole("button", { name: "Reintentar" }));

    expect(await screen.findByText("pay_unknown_1")).toBeInTheDocument();
  });
});

describe("PendingStatusBadge", () => {
  it("distinguishes pending and unknown states from definitive ones", () => {
    render(
      <div>
        <PendingStatusBadge status="PROCESSING" />
        <PendingStatusBadge status="UNKNOWN" />
        <PendingStatusBadge status="CAPTURED" />
      </div>,
    );

    const processing = screen
      .getByText("PROCESSING")
      .closest("[data-status-kind]");
    const unknown = screen.getByText("UNKNOWN").closest("[data-status-kind]");
    const captured = screen.getByText("CAPTURED").closest("[data-status-kind]");
    expect(processing).toHaveAttribute("data-status-kind", "pending");
    expect(unknown).toHaveAttribute("data-status-kind", "pending");
    expect(captured).toHaveAttribute("data-status-kind", "definitive");
    expect(unknown).toHaveTextContent("Incierto");
    expect(processing).toHaveTextContent("Pendiente");
  });
});

describe("PaymentDetailPage", () => {
  it("shows timeline and attempts for an UNKNOWN payment without action buttons", async () => {
    const fetchImpl = vi.fn<typeof fetch>(async (input) => {
      const url = new URL(String(input), "http://localhost");
      if (url.pathname.endsWith("/timeline")) {
        return jsonResponse({
          transitions: [
            {
              id: "his_1",
              payment_id: "pay_unknown_1",
              from_status: "CREATED",
              to_status: "UNKNOWN",
              reason: "authorization_unknown",
              occurred_at: "2026-12-26T10:01:00Z",
            },
          ],
          attempts: [
            {
              id: "att_1",
              payment_id: "pay_unknown_1",
              provider_id: "alpha-pay",
              operation: "AUTHORIZE",
              status: "UNKNOWN",
              failure_class: "UNKNOWN_OUTCOME",
              created_at: "2026-12-26T10:01:00Z",
              updated_at: "2026-12-26T10:01:00Z",
            },
          ],
          provider_operations: [],
          ledger_entries: [],
          webhook_deliveries: [],
        });
      }
      return jsonResponse(payment);
    });
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    render(
      <QueryClientProvider client={queryClient}>
        <MemoryRouter initialEntries={["/payments/pay_unknown_1"]}>
          <ApiProvider client={new ApiClient({ fetchImpl })}>
            <Routes>
              <Route path="/payments/:id" element={<PaymentDetailPage />} />
            </Routes>
          </ApiProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );

    expect(await screen.findByText("UNKNOWN_OUTCOME")).toBeInTheDocument();
    expect(screen.getByText(/authorization_unknown/)).toBeInTheDocument();
    expect(screen.getByRole("note")).toHaveTextContent("pendiente de resolucion");
    expect(
      screen.queryByRole("button", { name: /capturar|reembolsar|resolver/i }),
    ).not.toBeInTheDocument();
  });
});
