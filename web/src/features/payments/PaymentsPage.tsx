import { useQuery, keepPreviousData } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link, useSearchParams } from "react-router-dom";

import { useApiClient } from "../../api/api-context";
import { ApiProblemError, type PaymentFilters, type PaymentStatus } from "../../api/client";
import { EmptyState } from "../../components/EmptyState";
import { ErrorState } from "../../components/ErrorState";
import { PendingStatusBadge } from "../../components/PendingStatusBadge";
import { formatDateTime, formatMoney } from "./format";

const STATUS_OPTIONS: PaymentStatus[] = [
  "CREATED",
  "PROCESSING",
  "AUTHORIZED",
  "CAPTURED",
  "FAILED",
  "CANCELED",
  "UNKNOWN",
  "PARTIALLY_REFUNDED",
  "REFUNDED",
];

interface FilterFormState {
  status: string;
  merchantId: string;
  createdFrom: string;
  createdTo: string;
}

function formFromParams(params: URLSearchParams): FilterFormState {
  return {
    status: params.get("status") ?? "",
    merchantId: params.get("merchant_id") ?? "",
    createdFrom: params.get("created_from") ?? "",
    createdTo: params.get("created_to") ?? "",
  };
}

function filtersFromForm(form: FilterFormState): PaymentFilters {
  return {
    status: form.status ? (form.status as PaymentStatus) : undefined,
    merchantId: form.merchantId.trim() || undefined,
    createdFrom: form.createdFrom.trim() || undefined,
    createdTo: form.createdTo.trim() || undefined,
  };
}

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

export function PaymentsPage() {
  const client = useApiClient();
  const [searchParams, setSearchParams] = useSearchParams();
  const [cursorStack, setCursorStack] = useState<string[]>([]);

  const filters = filtersFromForm(formFromParams(searchParams));
  const cursor = searchParams.get("cursor") ?? undefined;

  const query = useQuery({
    queryKey: ["payments", filters, cursor ?? ""],
    queryFn: () => client.listPayments(filters, cursor, 20),
    placeholderData: keepPreviousData,
  });

  function applyFilters(form: FilterFormState) {
    const next = new URLSearchParams();
    const parsed = filtersFromForm(form);
    if (parsed.status) {
      next.set("status", parsed.status);
    }
    if (parsed.merchantId) {
      next.set("merchant_id", parsed.merchantId);
    }
    if (parsed.createdFrom) {
      next.set("created_from", parsed.createdFrom);
    }
    if (parsed.createdTo) {
      next.set("created_to", parsed.createdTo);
    }
    setCursorStack([]);
    setSearchParams(next);
  }

  function clearFilters() {
    setCursorStack([]);
    setSearchParams(new URLSearchParams());
  }

  function nextPage() {
    const nextCursor = query.data?.nextCursor;
    if (!nextCursor) {
      return;
    }
    setCursorStack((stack) => [...stack, cursor ?? ""]);
    const next = new URLSearchParams(searchParams);
    next.set("cursor", nextCursor);
    setSearchParams(next);
  }

  function previousPage() {
    if (cursorStack.length === 0) {
      return;
    }
    const stack = [...cursorStack];
    const previous = stack.pop() ?? "";
    setCursorStack(stack);
    const next = new URLSearchParams(searchParams);
    if (previous) {
      next.set("cursor", previous);
    } else {
      next.delete("cursor");
    }
    setSearchParams(next);
  }

  const page = query.data;
  const hasActiveFilters = Boolean(
    filters.status || filters.merchantId || filters.createdFrom || filters.createdTo,
  );

  return (
    <section aria-labelledby="payments-title" className="space-y-5">
      <div>
        <h1 id="payments-title" className="text-2xl font-bold tracking-tight">
          Pagos
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Investiga pagos simulados del tenant autenticado. Los estados
          pendientes o inciertos se marcan de forma diferenciada.
        </p>
      </div>

      <PaymentsFilters
        key={[
          filters.status ?? "",
          filters.merchantId ?? "",
          filters.createdFrom ?? "",
          filters.createdTo ?? "",
        ].join("|")}
        initial={formFromParams(searchParams)}
        hasActiveFilters={hasActiveFilters}
        onApply={applyFilters}
        onClear={clearFilters}
      />

      {query.isPending ? (
        <p role="status" className="text-sm text-slate-600">
          Cargando pagos...
        </p>
      ) : query.isError ? (
        <ErrorState
          message={errorMessage(query.error)}
          onRetry={() => {
            void query.refetch();
          }}
        />
      ) : page && page.items.length === 0 ? (
        <EmptyState
          title="No hay pagos para los filtros seleccionados"
          description="Prueba a ampliar el rango de fechas o limpiar los filtros."
          actionLabel="Limpiar filtros"
          onAction={clearFilters}
        />
      ) : page ? (
        <div className="overflow-hidden rounded-lg border border-slate-200 bg-white">
          <div className="overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <caption className="sr-only">
                Listado de pagos del tenant autenticado
              </caption>
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-4 py-2.5">
                    Pago
                  </th>
                  <th scope="col" className="px-4 py-2.5">
                    Estado
                  </th>
                  <th scope="col" className="px-4 py-2.5">
                    Importe
                  </th>
                  <th scope="col" className="px-4 py-2.5">
                    Referencia
                  </th>
                  <th scope="col" className="px-4 py-2.5">
                    Comercio
                  </th>
                  <th scope="col" className="px-4 py-2.5">
                    Creado (UTC)
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {page.items.map((payment) => (
                  <tr key={payment.id} className="hover:bg-slate-50">
                    <td className="px-4 py-3 font-mono text-xs">
                      <Link
                        to={`/payments/${encodeURIComponent(payment.id)}`}
                        className="text-sky-700 underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-sky-500"
                      >
                        {payment.id}
                      </Link>
                    </td>
                    <td className="px-4 py-3">
                      <PendingStatusBadge status={payment.status} />
                    </td>
                    <td className="whitespace-nowrap px-4 py-3">
                      {formatMoney(payment.amount)}
                    </td>
                    <td className="px-4 py-3">{payment.reference || "—"}</td>
                    <td className="px-4 py-3 font-mono text-xs">
                      {payment.merchantId}
                    </td>
                    <td className="whitespace-nowrap px-4 py-3">
                      {formatDateTime(payment.createdAt)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <div className="flex items-center justify-between border-t border-slate-200 bg-slate-50 px-4 py-3 text-sm">
            <span className="text-slate-600">
              {page.items.length} pago{page.items.length === 1 ? "" : "s"} en
              esta pagina
            </span>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={previousPage}
                disabled={cursorStack.length === 0}
                className="rounded-md border border-slate-300 px-3 py-1.5 font-medium text-slate-800 hover:bg-white disabled:cursor-not-allowed disabled:opacity-50 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                Anterior
              </button>
              <button
                type="button"
                onClick={nextPage}
                disabled={!page.nextCursor}
                className="rounded-md border border-slate-300 px-3 py-1.5 font-medium text-slate-800 hover:bg-white disabled:cursor-not-allowed disabled:opacity-50 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                Siguiente
              </button>
            </div>
          </div>
        </div>
      ) : null}
    </section>
  );
}

function PaymentsFilters({
  initial,
  hasActiveFilters,
  onApply,
  onClear,
}: {
  initial: FilterFormState;
  hasActiveFilters: boolean;
  onApply: (form: FilterFormState) => void;
  onClear: () => void;
}) {
  const [form, setForm] = useState<FilterFormState>(initial);

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    onApply(form);
  }

  return (
    <form
      onSubmit={handleSubmit}
      aria-label="Filtros de pagos"
      className="grid gap-4 rounded-lg border border-slate-200 bg-white p-4 sm:grid-cols-2 lg:grid-cols-5 lg:items-end"
    >
      <div>
        <label
          htmlFor="filter-status"
          className="block text-sm font-medium text-slate-700"
        >
          Estado
        </label>
        <select
          id="filter-status"
          name="status"
          value={form.status}
          onChange={(event) =>
            setForm({ ...form, status: event.target.value })
          }
          className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
        >
          <option value="">Todos</option>
          {STATUS_OPTIONS.map((status) => (
            <option key={status} value={status}>
              {status}
            </option>
          ))}
        </select>
      </div>
      <div>
        <label
          htmlFor="filter-merchant"
          className="block text-sm font-medium text-slate-700"
        >
          Comercio
        </label>
        <input
          id="filter-merchant"
          name="merchant_id"
          value={form.merchantId}
          onChange={(event) =>
            setForm({ ...form, merchantId: event.target.value })
          }
          placeholder="mer_dev"
          className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
        />
      </div>
      <div>
        <label
          htmlFor="filter-created-from"
          className="block text-sm font-medium text-slate-700"
        >
          Creado desde (RFC 3339)
        </label>
        <input
          id="filter-created-from"
          name="created_from"
          value={form.createdFrom}
          onChange={(event) =>
            setForm({ ...form, createdFrom: event.target.value })
          }
          placeholder="2026-12-26T00:00:00Z"
          className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
        />
      </div>
      <div>
        <label
          htmlFor="filter-created-to"
          className="block text-sm font-medium text-slate-700"
        >
          Creado hasta (RFC 3339)
        </label>
        <input
          id="filter-created-to"
          name="created_to"
          value={form.createdTo}
          onChange={(event) =>
            setForm({ ...form, createdTo: event.target.value })
          }
          placeholder="2026-12-27T00:00:00Z"
          className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
        />
      </div>
      <div className="flex gap-2">
        <button
          type="submit"
          className="rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
        >
          Aplicar filtros
        </button>
        {hasActiveFilters ? (
          <button
            type="button"
            onClick={onClear}
            className="rounded-md border border-slate-300 px-3 py-2 text-sm font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
          >
            Limpiar
          </button>
        ) : null}
      </div>
    </form>
  );
}
