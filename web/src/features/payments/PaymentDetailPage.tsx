import { useQuery } from "@tanstack/react-query";
import { Link, useParams } from "react-router-dom";

import { useApiClient } from "../../api/api-context";
import {
  ApiProblemError,
  type LedgerEntry,
  type PaymentTimeline,
} from "../../api/client";
import { ErrorState } from "../../components/ErrorState";
import { PendingStatusBadge } from "../../components/PendingStatusBadge";
import { isPendingStatus } from "../../components/pendingStatus";
import { formatDateTime, formatMoney } from "./format";

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

function entryBalanced(entry: LedgerEntry): boolean {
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

function EmptyHint({ children }: { children: string }) {
  return <p className="text-sm text-slate-600">{children}</p>;
}

export function PaymentDetailPage() {
  const client = useApiClient();
  const { id = "" } = useParams<{ id: string }>();

  const paymentQuery = useQuery({
    queryKey: ["payment", id],
    queryFn: () => client.getPayment(id),
    enabled: id !== "",
  });
  const timelineQuery = useQuery({
    queryKey: ["payment-timeline", id],
    queryFn: () => client.getPaymentTimeline(id),
    enabled: id !== "",
  });

  if (!id) {
    return (
      <ErrorState
        message="Falta el identificador del pago"
        onRetry={() => globalThis.location.reload()}
      />
    );
  }

  if (paymentQuery.isPending || timelineQuery.isPending) {
    return (
      <p role="status" className="text-sm text-slate-600">
        Cargando detalle del pago...
      </p>
    );
  }

  if (paymentQuery.isError || timelineQuery.isError) {
    const error = paymentQuery.error ?? timelineQuery.error;
    return (
      <ErrorState
        message={errorMessage(error)}
        onRetry={() => {
          void paymentQuery.refetch();
          void timelineQuery.refetch();
        }}
      />
    );
  }

  const payment = paymentQuery.data;
  const timeline = timelineQuery.data;
  if (!payment || !timeline) {
    return null;
  }

  return (
    <article className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <Link
            to="/payments"
            className="text-sm font-medium text-sky-700 underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-sky-500"
          >
            ← Volver a pagos
          </Link>
          <h1 className="mt-1 break-all font-mono text-xl font-bold tracking-tight">
            {payment.id}
          </h1>
        </div>
        <PendingStatusBadge status={payment.status} />
      </div>

      {isPendingStatus(payment.status) ? (
        <p
          role="note"
          className="rounded-lg border border-amber-400 bg-amber-50 px-4 py-3 text-sm text-amber-950"
        >
          {payment.status === "UNKNOWN"
            ? "El resultado del pago es incierto y esta pendiente de resolucion. Consulta la evidencia sin modificar el pago."
            : "El pago esta pendiente de resolucion. Revisa los intentos y la linea de tiempo para ver el estado actual."}
        </p>
      ) : null}

      <section
        aria-labelledby="summary-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="summary-title" className="text-base font-semibold">
          Resumen
        </h2>
        <dl className="mt-3 grid gap-3 text-sm sm:grid-cols-2 lg:grid-cols-4">
          <div>
            <dt className="text-slate-500">Importe</dt>
            <dd className="font-medium">{formatMoney(payment.amount)}</dd>
          </div>
          <div>
            <dt className="text-slate-500">Capturado</dt>
            <dd className="font-medium">
              {formatMoney(payment.capturedAmount)}
            </dd>
          </div>
          <div>
            <dt className="text-slate-500">Reembolsado</dt>
            <dd className="font-medium">
              {formatMoney(payment.refundedAmount)}
            </dd>
          </div>
          <div>
            <dt className="text-slate-500">Version</dt>
            <dd className="font-medium">{payment.version}</dd>
          </div>
          <div>
            <dt className="text-slate-500">Referencia</dt>
            <dd className="font-medium">{payment.reference || "—"}</dd>
          </div>
          <div>
            <dt className="text-slate-500">Comercio</dt>
            <dd className="font-mono text-xs font-medium">
              {payment.merchantId}
            </dd>
          </div>
          <div>
            <dt className="text-slate-500">Creado (UTC)</dt>
            <dd className="font-medium">{formatDateTime(payment.createdAt)}</dd>
          </div>
          <div>
            <dt className="text-slate-500">Actualizado (UTC)</dt>
            <dd className="font-medium">{formatDateTime(payment.updatedAt)}</dd>
          </div>
        </dl>
      </section>

      <section
        aria-labelledby="timeline-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="timeline-title" className="text-base font-semibold">
          Linea de tiempo
        </h2>
        {timeline.transitions.length === 0 ? (
          <EmptyHint>Sin transiciones de estado registradas.</EmptyHint>
        ) : (
          <ol className="mt-3 space-y-3 border-l-2 border-slate-200 pl-4">
            {timeline.transitions.map((transition) => (
              <li key={transition.id} className="text-sm">
                <p className="font-medium">
                  {transition.fromStatus
                    ? `${transition.fromStatus} → ${transition.toStatus}`
                    : transition.toStatus}
                </p>
                <p className="text-slate-600">
                  {transition.reason} · {formatDateTime(transition.occurredAt)}
                  {transition.attemptId
                    ? ` · intento ${transition.attemptId}`
                    : ""}
                </p>
              </li>
            ))}
          </ol>
        )}
      </section>

      <section
        aria-labelledby="attempts-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="attempts-title" className="text-base font-semibold">
          Intentos
        </h2>
        {timeline.attempts.length === 0 ? (
          <EmptyHint>Sin intentos registrados.</EmptyHint>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-3 py-2">
                    Operacion
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Proveedor
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Estado
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Clase de error
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Referencia proveedor
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Creado (UTC)
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {timeline.attempts.map((attempt) => (
                  <tr key={attempt.id}>
                    <td className="px-3 py-2 font-medium">
                      {attempt.operation}
                    </td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {attempt.providerId}
                    </td>
                    <td className="px-3 py-2">{attempt.status}</td>
                    <td className="px-3 py-2">
                      {attempt.failureClass || "—"}
                    </td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {attempt.providerReference || "—"}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(attempt.createdAt)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section
        aria-labelledby="operations-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="operations-title" className="text-base font-semibold">
          Operaciones de proveedor
        </h2>
        {timeline.providerOperations.length === 0 ? (
          <EmptyHint>Sin operaciones de proveedor registradas.</EmptyHint>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-3 py-2">
                    Tipo
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Proveedor
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Estado
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Clase de error
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Inicio (UTC)
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Fin (UTC)
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {timeline.providerOperations.map((operation) => (
                  <tr key={operation.id}>
                    <td className="px-3 py-2 font-medium">
                      {operation.type}
                    </td>
                    <td className="px-3 py-2 font-mono text-xs">
                      {operation.providerId}
                    </td>
                    <td className="px-3 py-2">{operation.state}</td>
                    <td className="px-3 py-2">
                      {operation.errorClass || "—"}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(operation.startedAt)}
                    </td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(operation.finishedAt)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section
        aria-labelledby="ledger-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="ledger-title" className="text-base font-semibold">
          Asientos contables
        </h2>
        {timeline.ledgerEntries.length === 0 ? (
          <EmptyHint>Sin asientos contables asociados.</EmptyHint>
        ) : (
          <div className="mt-3 space-y-4">
            {timeline.ledgerEntries.map((entry) => (
              <div
                key={entry.id}
                className="rounded-md border border-slate-200 p-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-2 text-sm">
                  <p className="font-medium">
                    {entry.sourceType} · {entry.description || entry.sourceId}
                  </p>
                  <span
                    className={`rounded-full border px-2 py-0.5 text-xs font-semibold ${
                      entryBalanced(entry)
                        ? "border-emerald-300 bg-emerald-50 text-emerald-900"
                        : "border-rose-300 bg-rose-50 text-rose-900"
                    }`}
                  >
                    {entryBalanced(entry) ? "Balanceado" : "Desbalanceado"}
                  </span>
                </div>
                <p className="mt-1 text-xs text-slate-600">
                  {entry.id} · {formatDateTime(entry.createdAt)}
                </p>
                <div className="mt-2 overflow-x-auto">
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
          </div>
        )}
      </section>

      <section
        aria-labelledby="webhooks-title"
        className="rounded-lg border border-slate-200 bg-white p-4"
      >
        <h2 id="webhooks-title" className="text-base font-semibold">
          Entregas de webhook
        </h2>
        {timeline.webhookDeliveries.length === 0 ? (
          <EmptyHint>Sin entregas de webhook para este pago.</EmptyHint>
        ) : (
          <div className="mt-3 overflow-x-auto">
            <table className="min-w-full divide-y divide-slate-200 text-sm">
              <thead className="bg-slate-50 text-left text-xs uppercase tracking-wide text-slate-600">
                <tr>
                  <th scope="col" className="px-3 py-2">
                    Evento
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
                    Ultimo error
                  </th>
                  <th scope="col" className="px-3 py-2">
                    Creado (UTC)
                  </th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {timeline.webhookDeliveries.map((delivery) => (
                  <tr key={delivery.id}>
                    <td className="px-3 py-2">{delivery.eventType}</td>
                    <td className="px-3 py-2">{delivery.status}</td>
                    <td className="px-3 py-2">{delivery.attempts}</td>
                    <td className="px-3 py-2">
                      {delivery.lastStatusCode || "—"}
                    </td>
                    <td className="px-3 py-2">{delivery.lastError || "—"}</td>
                    <td className="whitespace-nowrap px-3 py-2">
                      {formatDateTime(delivery.createdAt)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <RoutingDecisionSection timeline={timeline} />
    </article>
  );
}

function RoutingDecisionSection({ timeline }: { timeline: PaymentTimeline }) {
  const decision = timeline.routingDecision;
  return (
    <section
      aria-labelledby="routing-title"
      className="rounded-lg border border-slate-200 bg-white p-4"
    >
      <h2 id="routing-title" className="text-base font-semibold">
        Decision de ruteo
      </h2>
      {!decision ? (
        <EmptyHint>Sin decision de ruteo registrada.</EmptyHint>
      ) : (
        <div className="mt-3 space-y-2 text-sm">
          <p>
            <span className="text-slate-500">Proveedor seleccionado:</span>{" "}
            <span className="font-mono">{decision.providerId}</span> ·{" "}
            {decision.operation}
          </p>
          <p>
            <span className="text-slate-500">Politica:</span>{" "}
            {decision.policyId} v{decision.policyVersion}
          </p>
          <p>
            <span className="text-slate-500">Ranking:</span>{" "}
            {decision.ranked.join(", ") || "—"}
          </p>
          {decision.excluded.length > 0 ? (
            <ul className="list-inside list-disc text-slate-700">
              {decision.excluded.map((item) => (
                <li key={`${item.providerId}-${item.reason}`}>
                  <span className="font-mono">{item.providerId}</span>:{" "}
                  {item.reason}
                </li>
              ))}
            </ul>
          ) : null}
          <p className="text-slate-700">{decision.explanation}</p>
        </div>
      )}
    </section>
  );
}
