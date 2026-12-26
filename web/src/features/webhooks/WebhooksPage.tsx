import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";

import { useApiClient } from "../../api/api-context";
import { ApiProblemError } from "../../api/client";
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

export function WebhooksPage() {
  const client = useApiClient();
  const queryClient = useQueryClient();
  const pager = useCursorPager();
  const [form, setForm] = useState({ status: "", endpointId: "" });
  const [applied, setApplied] = useState({ status: "", endpointId: "" });
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [reason, setReason] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [feedback, setFeedback] = useState<{
    kind: "success" | "error";
    message: string;
  } | null>(null);

  const query = useQuery({
    queryKey: ["webhook-deliveries", applied, pager.cursor ?? ""],
    queryFn: () =>
      client.listWebhookDeliveries({
        status: applied.status || undefined,
        endpointId: applied.endpointId || undefined,
        cursor: pager.cursor,
        limit: 20,
      }),
  });

  function applyFilters(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setApplied({
      status: form.status,
      endpointId: form.endpointId.trim(),
    });
    pager.reset();
  }

  function clearFilters() {
    setForm({ status: "", endpointId: "" });
    setApplied({ status: "", endpointId: "" });
    pager.reset();
  }

  async function handleReplay(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!selectedId) {
      return;
    }
    if (!reason.trim()) {
      setFeedback({ kind: "error", message: "El motivo es obligatorio." });
      return;
    }
    setSubmitting(true);
    setFeedback(null);
    try {
      const delivery = await client.replayWebhookDelivery(
        selectedId,
        reason.trim(),
      );
      setFeedback({
        kind: "success",
        message: `Entrega ${delivery.id} reenviada en estado ${delivery.status}.`,
      });
      setSelectedId(null);
      setReason("");
      await queryClient.invalidateQueries({
        queryKey: ["webhook-deliveries"],
      });
    } catch (error) {
      setFeedback({ kind: "error", message: errorMessage(error) });
    } finally {
      setSubmitting(false);
    }
  }

  const page = query.data;

  return (
    <section aria-labelledby="webhooks-title" className="space-y-5">
      <div>
        <h1 id="webhooks-title" className="text-2xl font-bold tracking-tight">
          Webhooks
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Entregas de webhooks del tenant autenticado y reenvio manual con
          motivo.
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
          {feedback.message}
        </div>
      ) : null}

      <form
        onSubmit={applyFilters}
        aria-label="Filtros de webhooks"
        className="grid gap-4 rounded-lg border border-slate-200 bg-white p-4 sm:grid-cols-3 sm:items-end"
      >
        <div>
          <label
            htmlFor="webhook-status"
            className="block text-sm font-medium text-slate-700"
          >
            Estado
          </label>
          <select
            id="webhook-status"
            value={form.status}
            onChange={(event) =>
              setForm({ ...form, status: event.target.value })
            }
            className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
          >
            <option value="">Todos</option>
            <option value="PENDING">PENDING</option>
            <option value="DELIVERED">DELIVERED</option>
            <option value="DEAD">DEAD</option>
          </select>
        </div>
        <div>
          <label
            htmlFor="webhook-endpoint"
            className="block text-sm font-medium text-slate-700"
          >
            Endpoint
          </label>
          <input
            id="webhook-endpoint"
            value={form.endpointId}
            onChange={(event) =>
              setForm({ ...form, endpointId: event.target.value })
            }
            placeholder="whe_..."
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
          {applied.status || applied.endpointId ? (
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
          Cargando entregas...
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
          title="No hay entregas de webhook para los filtros seleccionados"
          description="Limpia los filtros o registra un endpoint para recibir eventos."
          actionLabel="Limpiar filtros"
          onAction={clearFilters}
        />
      ) : page ? (
        <div className="overflow-hidden rounded-lg border border-slate-200 bg-white">
          <div className="overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-3 py-2">
                    Evento
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Endpoint
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Estado
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Intentos
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Ultimo codigo
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Error
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Creado (UTC)
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Acciones
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {page.items.map((delivery) => (
                  <tr key={delivery.id} data-delivery-id={delivery.id}>
                    <td className="px-3 py-2">
                      <p className="font-medium">{delivery.eventType}</p>
                      <p className="font-mono text-xs text-slate-600">
                        {delivery.id}
                      </p>
                    </td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {delivery.endpointId}
                    </td>
                    <td className="px-3 py-2">{delivery.status}</td>
                    <td className="px-3 py-2">{delivery.attempts}</td>
                    <td className="px-3 py-2">
                      {delivery.lastStatusCode || "—"}
                    </td>
                    <td className="px-3 py-2">{delivery.lastError || "—"}</td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(delivery.createdAt)}
                    </td>
                    <td className="px-3 py-2">
                      <PermissionGate permission="webhooks:write">
                        <button
                          type="button"
                          onClick={() => {
                            setSelectedId(delivery.id);
                            setFeedback(null);
                          }}
                          className="rounded-md border border-slate-300 px-2.5 py-1 text-xs font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
                        >
                          Reenviar entrega
                        </button>
                      </PermissionGate>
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
            summary={`${page.items.length} entrega${page.items.length === 1 ? "" : "s"} en esta pagina`}
          />
        </div>
      ) : null}

      {selectedId ? (
        <PermissionGate permission="webhooks:write">
          <form
            onSubmit={handleReplay}
            aria-label="Reenviar entrega"
            className="rounded-lg border border-slate-200 bg-white p-4"
          >
            <h2 className="text-base font-semibold">
              Reenviar entrega {selectedId}
            </h2>
            <div className="mt-3">
              <label
                htmlFor="replay-reason"
                className="block text-sm font-medium text-slate-700"
              >
                Motivo (obligatorio)
              </label>
              <textarea
                id="replay-reason"
                required
                rows={2}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              />
            </div>
            <div className="mt-3 flex gap-2">
              <button
                type="submit"
                disabled={submitting}
                className="rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 disabled:opacity-60 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
              >
                {submitting ? "Reenviando..." : "Confirmar reenvio"}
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
