import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";

import { useApiClient } from "../../api/api-context";
import {
  ApiProblemError,
  type ReconciliationDiscrepancy,
} from "../../api/client";
import { EmptyState } from "../../components/EmptyState";
import { ErrorState } from "../../components/ErrorState";
import { PaginationControls } from "../../components/PaginationControls";
import { PermissionGate } from "../../components/PermissionGate";
import { useCursorPager } from "../../hooks/useCursorPager";
import { formatDateTime } from "../payments/format";

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

interface ResolveFeedback {
  kind: "success" | "error";
  message: string;
  discrepancy?: ReconciliationDiscrepancy;
}

export function ReconciliationPage() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  const pager = useCursorPager();
  const [form, setForm] = useState({ status: "", providerId: "" });
  const [applied, setApplied] = useState({ status: "", providerId: "" });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [resolution, setResolution] = useState("MANUAL");
  const [reason, setReason] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [feedback, setFeedback] = useState<ResolveFeedback | null>(null);

  const discrepanciesQuery = useQuery({
    queryKey: ["reconciliation-discrepancies", applied, pager.cursor ?? ""],
    queryFn: () =>
      client.listDiscrepancies({
        status: applied.status || undefined,
        providerId: applied.providerId || undefined,
        cursor: pager.cursor,
        limit: 20,
      }),
  });
  const runsQuery = useQuery({
    queryKey: ["reconciliation-runs"],
    queryFn: () => client.listReconciliationRuns({ limit: 10 }),
  });

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setApplied({
      status: form.status,
      providerId: form.providerId.trim(),
    });
    pager.reset();
  }

  function clearFilters() {
    setForm({ status: "", providerId: "" });
    setApplied({ status: "", providerId: "" });
    pager.reset();
  }

  async function handleResolve(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selectedId) {
      return;
    }
    if (!reason.trim()) {
      setFeedback({
        kind: "error",
        message: "El motivo es obligatorio para resolver la discrepancia.",
      });
      return;
    }
    setSubmitting(true);
    setFeedback(null);
    try {
      const resolved = await client.resolveDiscrepancy(selectedId, {
        resolution,
        reason: reason.trim(),
      });
      setFeedback({
        kind: "success",
        message: "Discrepancia resuelta manualmente.",
        discrepancy: resolved,
      });
      setSelectedId(null);
      setReason("");
      setResolution("MANUAL");
      await Promise.all([
        queryClient.invalidateQueries({
          queryKey: ["reconciliation-discrepancies"],
        }),
        queryClient.invalidateQueries({ queryKey: ["reconciliation-runs"] }),
      ]);
    } catch (error) {
      setFeedback({ kind: "error", message: errorMessage(error) });
    } finally {
      setSubmitting(false);
    }
  }

  const page = discrepanciesQuery.data;
  const runs = runsQuery.data?.items ?? [];

  return (
    <section aria-labelledby="reconciliation-title" className="space-y-5">
      <div>
        <h1
          id="reconciliation-title"
          className="text-2xl font-bold tracking-tight"
        >
          Conciliacion
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Runs de conciliacion y discrepancias entre las operaciones internas y
          el extracto del proveedor.
        </p>
      </div>

      {feedback ? (
        <div
          role={feedback.kind === "error" ? "alert" : "status"}
          className={`rounded-lg border px-4 py-3 text-sm ${
            feedback.kind === "error"
              ? "border-rose-300 bg-rose-50 text-rose-900"
              : "border-emerald-300 bg-emerald-50 text-emerald-900"
          }`}
        >
          <p className="font-medium">{feedback.message}</p>
          {feedback.discrepancy ? (
            <p className="mt-1">
              Auditoria: {feedback.discrepancy.resolvedBy} ·{" "}
              {feedback.discrepancy.resolution} ·{" "}
              {feedback.discrepancy.reason} ·{" "}
              {formatDateTime(feedback.discrepancy.resolvedAt)}
            </p>
          ) : null}
        </div>
      ) : null}

      <section
        aria-labelledby="runs-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="runs-title" className="text-base font-semibold">
          Runs recientes
        </h2>
        {runsQuery.isError ? (
          <ErrorState
            message={errorMessage(runsQuery.error)}
            onRetry={() => {
              void runsQuery.refetch();
            }}
          />
        ) : runs.length === 0 ? (
          <p className="mt-2 text-sm text-slate-600">
            Sin runs de conciliacion registrados.
          </p>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-3 py-2">
                    Run
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Proveedor
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Estado
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Checked / Matched
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Discrepancias
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Creado (UTC)
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {runs.map((run) => (
                  <tr key={run.id}>
                    <td className="px-3 py-2 font-mono text-xs">{run.id}</td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {run.providerId}
                    </td>
                    <td className="px-3 py-2">{run.status}</td>
                    <td className="px-3 py-2">
                      {run.checked} / {run.matched}
                    </td>
                    <td className="px-3 py-2">{run.discrepancyCount}</td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(run.createdAt)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <form
        onSubmit={applyFilters}
        aria-label="Filtros de discrepancias"
        className="grid gap-4 rounded-lg border border-slate-200 bg-white p-4 sm:grid-cols-3 sm:items-end"
      >
        <div>
          <label
            htmlFor="discrepancy-status"
            className="block text-sm font-medium text-slate-700"
          >
            Estado
          </label>
          <select
            id="discrepancy-status"
            value={form.status}
            onChange={(event) =>
              setForm({ ...form, status: event.target.value })
            }
            className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
          >
            <option value="">Todos</option>
            <option value="OPEN">OPEN</option>
            <option value="RESOLVED_AUTO">RESOLVED_AUTO</option>
            <option value="RESOLVED_MANUAL">RESOLVED_MANUAL</option>
          </select>
        </div>
        <div>
          <label
            htmlFor="discrepancy-provider"
            className="block text-sm font-medium text-slate-700"
          >
            Proveedor
          </label>
          <input
            id="discrepancy-provider"
            value={form.providerId}
            onChange={(event) =>
              setForm({ ...form, providerId: event.target.value })
            }
            placeholder="alpha-pay"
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
          {applied.status || applied.providerId ? (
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

      <section
        aria-labelledby="discrepancies-title"
        className="rounded-lg border border-slate-200 bg-white"
      >
        <h2 id="discrepancies-title" className="p-4 text-base font-semibold">
          Discrepancias
        </h2>
        {discrepanciesQuery.isPending ? (
          <p role="status" className="px-4 pb-4 text-sm text-slate-600">
            Cargando discrepancias...
          </p>
        ) : discrepanciesQuery.isError ? (
          <div className="p-4">
            <ErrorState
              message={errorMessage(discrepanciesQuery.error)}
              onRetry={() => {
                void discrepanciesQuery.refetch();
              }}
            />
          </div>
        ) : page && page.items.length === 0 ? (
          <div className="p-4">
            <EmptyState
              title="No hay discrepancias para los filtros seleccionados"
              description="Prueba a ampliar el filtro de estado o proveedor."
              actionLabel="Limpiar filtros"
              onAction={clearFilters}
            />
          </div>
        ) : page ? (
          <>
            <div className="overflow-x-auto">
              <table className="min-w-full divide-y divide-slate-200 text-sm">
                <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                  <tr>
                    <th scope="col" className="px-3 py-2">
                      Tipo
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Estado
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Proveedor
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Ref. externa
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Ref. interna
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Pago
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Auditoria
                    </th>
                    <th scope="col" className="px-3 py-2">
                      Acciones
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-100">
                  {page.items.map((item) => (
                    <tr key={item.id} data-discrepancy-id={item.id}>
                      <td className="px-3 py-2 font-medium">{item.type}</td>
                      <td className="px-3 py-2">{item.status}</td>
                      <td className="px-3 py-2 font-mono text-xs">
                        {item.providerId}
                      </td>
                      <td className="px-3 py-2 font-mono text-xs">
                        {item.externalRef || "—"}
                      </td>
                      <td className="px-3 py-2 font-mono text-xs">
                        {item.internalRef || "—"}
                      </td>
                      <td className="px-3 py-2 font-mono text-xs">
                        {item.paymentId || "—"}
                      </td>
                      <td className="px-3 py-2 text-xs">
                        {item.resolvedBy
                          ? `${item.resolvedBy} · ${item.resolution} · ${item.reason} · ${formatDateTime(item.resolvedAt)}`
                          : "—"}
                      </td>
                      <td className="px-3 py-2">
                        {item.status === "OPEN" ? (
                          <PermissionGate permission="reconciliation:write">
                            <button
                              type="button"
                              onClick={() => {
                                setSelectedId(item.id);
                                setFeedback(null);
                              }}
                              className="rounded-md border border-slate-300 px-2.5 py-1 text-xs font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
                            >
                              Resolver discrepancia
                            </button>
                          </PermissionGate>
                        ) : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <PaginationControls
              hasPrevious={pager.hasPrevious}
              hasNext={Boolean(page.nextCursor)}
              onPrevious={pager.previous}
              onNext={() => pager.next(page.nextCursor)}
              summary={`${page.items.length} discrepancia${page.items.length === 1 ? "" : "s"} en esta pagina`}
            />
          </>
        ) : null}
      </section>

      {selectedId ? (
        <PermissionGate permission="reconciliation:write">
          <form
            onSubmit={handleResolve}
            aria-label="Resolver discrepancia"
            className="rounded-lg border border-slate-200 bg-white p-4"
          >
            <h2 className="text-base font-semibold">
              Resolver discrepancia {selectedId}
            </h2>
            <div className="mt-3 grid gap-4 sm:grid-cols-3">
              <div>
                <label
                  htmlFor="resolve-resolution"
                  className="block text-sm font-medium text-slate-700"
                >
                  Resolucion
                </label>
                <select
                  id="resolve-resolution"
                  value={resolution}
                  onChange={(event) => setResolution(event.target.value)}
                  className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
                >
                  <option value="MANUAL">MANUAL</option>
                  <option value="WRITE_OFF">WRITE_OFF</option>
                  <option value="ACCEPT_PROVIDER">ACCEPT_PROVIDER</option>
                </select>
              </div>
              <div className="sm:col-span-2">
                <label
                  htmlFor="resolve-reason"
                  className="block text-sm font-medium text-slate-700"
                >
                  Motivo (obligatorio)
                </label>
                <textarea
                  id="resolve-reason"
                  required
                  value={reason}
                  onChange={(event) => setReason(event.target.value)}
                  rows={2}
                  maxLength={500}
                  className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
                />
              </div>
            </div>
            <div className="mt-3 flex gap-2">
              <button
                type="submit"
                disabled={submitting}
                className="rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 disabled:opacity-60 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
              >
                {submitting ? "Resolviendo..." : "Confirmar resolucion"}
              </button>
              <button
                type="button"
                onClick={() => setSelectedId(null)}
                className="rounded-md border border-slate-300 px-3 py-2 text-sm font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                Cancelar
              </button>
            </div>
          </form>
        </PermissionGate>
      ) : null}
    </section>
  );
}
