import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";

import { useApiClient } from "../../api/api-context";
import { ApiProblemError, type LedgerEntry } from "../../api/client";
import { EmptyState } from "../../components/EmptyState";
import { ErrorState } from "../../components/ErrorState";
import { PaginationControls } from "../../components/PaginationControls";
import { useCursorPager } from "../../hooks/useCursorPager";
import { formatDateTime, formatMoney } from "../payments/format";

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

function isEntryBalanced(entry: LedgerEntry): boolean {
  let debits = 0;
  let credits = 0;
  for (const posting of entry.postings) {
    if (posting.direction === "DEBIT") {
      debits += posting.amount.minorUnits;
    } else {
      credits += posting.amount.minorUnits;
    }
  }
  return debits > 0 && debits === credits;
}

export function LedgerPage() {
  const client = useApiClient();
  const pager = useCursorPager();
  const [applied, setApplied] = useState({ paymentId: "", accountId: "" });
  const [form, setForm] = useState({ paymentId: "", accountId: "" });

  const query = useQuery({
    queryKey: ["ledger", applied, pager.cursor ?? ""],
    queryFn: () =>
      client.listLedgerEntries({
        paymentId: applied.paymentId || undefined,
        accountId: applied.accountId || undefined,
        cursor: pager.cursor,
        limit: 20,
      }),
  });

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setApplied({
      paymentId: form.paymentId.trim(),
      accountId: form.accountId.trim(),
    });
    pager.reset();
  }

  function clearFilters() {
    setForm({ paymentId: "", accountId: "" });
    setApplied({ paymentId: "", accountId: "" });
    pager.reset();
  }

  const page = query.data;
  const hasFilters = Boolean(applied.paymentId || applied.accountId);

  return (
    <section aria-labelledby="ledger-title" className="space-y-5">
      <div>
        <h1 id="ledger-title" className="text-2xl font-bold tracking-tight">
          Ledger
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Asientos contables inmutables de partida doble con sus postings.
        </p>
      </div>

      <form
        onSubmit={applyFilters}
        aria-label="Filtros de ledger"
        className="grid gap-4 rounded-lg border border-slate-200 bg-white p-4 sm:grid-cols-3 sm:items-end"
      >
        <div>
          <label
            htmlFor="ledger-payment"
            className="block text-sm font-medium text-slate-700"
          >
            Pago
          </label>
          <input
            id="ledger-payment"
            value={form.paymentId}
            onChange={(event) =>
              setForm({ ...form, paymentId: event.target.value })
            }
            placeholder="pay_..."
            className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
          />
        </div>
        <div>
          <label
            htmlFor="ledger-account"
            className="block text-sm font-medium text-slate-700"
          >
            Cuenta
          </label>
          <input
            id="ledger-account"
            value={form.accountId}
            onChange={(event) =>
              setForm({ ...form, accountId: event.target.value })
            }
            placeholder="lac_..."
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
          {hasFilters ? (
            <button
              type="button"
              onClick={clearFilters}
              className="rounded-md border border-slate-300 px-3 py-2 text-sm font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
            >
              Limpiar
            </button>
          ) : null}
        </div>
      </form>

      {query.isPending ? (
        <p role="status" className="text-sm text-slate-600">
          Cargando asientos...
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
          title="No hay asientos contables para los filtros seleccionados"
          description="Limpia los filtros o captura un pago para generar asientos."
          actionLabel="Limpiar filtros"
          onAction={clearFilters}
        />
      ) : page ? (
        <div className="space-y-4">
          {page.items.map((entry) => (
            <div
              key={entry.id}
              className="rounded-lg border border-slate-200 bg-white p-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
                <p className="font-medium">
                  {entry.sourceType} · {entry.description || entry.sourceId}
                </p>
                <span
                  data-balance={isEntryBalanced(entry) ? "balanced" : "unbalanced"}
                  className={`rounded-full border px-2 py-0.5 text-xs font-semibold ${
                    isEntryBalanced(entry)
                      ? "border-emerald-300 bg-emerald-50 text-emerald-900"
                      : "border-rose-300 bg-rose-50 text-rose-900"
                  }`}
                >
                  {isEntryBalanced(entry) ? "Balanceado" : "Desbalanceado"}
                </span>
              </div>
              <p className="mt-1 text-xs text-slate-600">
                {entry.id} ·{" "}
                {entry.paymentId ? (
                  <Link
                    to={`/payments/${encodeURIComponent(entry.paymentId)}`}
                    className="text-sky-700 underline-offset-2 hover:underline"
                  >
                    {entry.paymentId}
                  </Link>
                ) : (
                  "sin pago"
                )}{" "}
                · {formatDateTime(entry.createdAt)}
              </p>
              <div className="mt-3 overflow-x-auto">
                <table className="min-w-full divide-y divide-slate-200 text-sm">
                  <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                    <tr>
                      <th scope="col" className="px-3 py-2">
                        Cuenta
                      </th>
                      <th scope="col" className="px-3 py-2">
                        Direccion
                      </th>
                      <th scope="col" className="px-3 py-2">
                        Importe
                      </th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-slate-100">
                    {entry.postings.map((posting, index) => (
                      <tr key={`${entry.id}-${posting.accountId}-${index}`}>
                        <td className="px-3 py-2 font-mono text-xs">
                          {posting.accountId}
                        </td>
                        <td className="px-3 py-2">{posting.direction}</td>
                        <td className="px-3 py-2">
                          {formatMoney(posting.amount)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          ))}
          <div className="overflow-hidden rounded-lg border border-slate-200 bg-white">
            <PaginationControls
              hasPrevious={pager.hasPrevious}
              hasNext={Boolean(page.nextCursor)}
              onPrevious={pager.previous}
              onNext={() => pager.next(page.nextCursor)}
              summary={`${page.items.length} asiento${page.items.length === 1 ? "" : "s"} en esta pagina`}
            />
          </div>
        </div>
      ) : null}
    </section>
  );
}
