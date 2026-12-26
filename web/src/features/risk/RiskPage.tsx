import { useQuery } from "@tanstack/react-query";
import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";

import { useApiClient } from "../../api/api-context";
import { ApiProblemError } from "../../api/client";
import { EmptyState } from "../../components/EmptyState";
import { ErrorState } from "../../components/ErrorState";
import { PermissionGate } from "../../components/PermissionGate";
import { formatDateTime } from "../payments/format";

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

export function RiskPage() {
  const client = useApiClient();
  const [paymentId, setPaymentId] = useState("");
  const [decision, setDecision] = useState<"APPROVE" | "REJECT">("APPROVE");
  const [reason, setReason] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [feedback, setFeedback] = useState<{
    kind: "success" | "error";
    message: string;
    paymentId?: string;
  } | null>(null);

  const query = useQuery({
    queryKey: ["risk-policies"],
    queryFn: () => client.listRiskPolicies(),
  });

  async function handleReview(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!paymentId.trim() || !reason.trim()) {
      setFeedback({
        kind: "error",
        message: "El pago y el motivo son obligatorios.",
      });
      return;
    }
    setSubmitting(true);
    setFeedback(null);
    try {
      const payment = await client.reviewRisk(paymentId.trim(), {
        decision,
        reason: reason.trim(),
      });
      setFeedback({
        kind: "success",
        message: `Revision de riesgo registrada para ${payment.id} (estado ${payment.status}).`,
        paymentId: payment.id,
      });
      setPaymentId("");
      setReason("");
    } catch (error) {
      setFeedback({ kind: "error", message: errorMessage(error) });
    } finally {
      setSubmitting(false);
    }
  }

  const policies = query.data ?? [];

  return (
    <section aria-labelledby="risk-title" className="space-y-5">
      <div>
        <h1 id="risk-title" className="text-2xl font-bold tracking-tight">
          Riesgo
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Politicas de riesgo del tenant y revision manual de pagos retenidos.
        </p>
      </div>

      {query.isPending ? (
        <p role="status" className="text-sm text-slate-600">
          Cargando politicas de riesgo...
        </p>
      ) : query.isError ? (
        <ErrorState
          message={errorMessage(query.error)}
          onRetry={() => {
            void query.refetch();
          }}
        />
      ) : policies.length === 0 ? (
        <EmptyState
          title="No hay politicas de riesgo registradas"
          description="Se creara la politica por defecto en la primera autorizacion."
        />
      ) : (
        <div className="space-y-4">
          {policies.map((policy) => (
            <article
              key={policy.id}
              className="rounded-lg border border-slate-200 bg-white p-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="text-base font-semibold">
                  Politica v{policy.version}
                </h2>
                <span className="rounded-full border border-slate-300 bg-slate-100 px-2 py-0.5 text-xs font-semibold text-slate-800">
                  {policy.status}
                </span>
              </div>
              <p className="mt-1 text-xs text-slate-600">
                {policy.id} · {formatDateTime(policy.createdAt)}
              </p>
              {policy.rules.length === 0 ? (
                <p className="mt-2 text-sm text-slate-600">
                  Sin reglas configuradas.
                </p>
              ) : (
                <ul className="mt-2 list-inside list-disc space-y-1 text-sm text-slate-700">
                  {policy.rules.map((rule) => (
                    <li key={rule.id}>
                      <span className="font-medium">{rule.type}</span> ({rule.id})
                      {rule.threshold !== undefined
                        ? ` · umbral ${rule.threshold}`
                        : ""}
                      {rule.windowSeconds !== undefined
                        ? ` · ventana ${rule.windowSeconds}s`
                        : ""}
                      {rule.merchantId ? ` · comercio ${rule.merchantId}` : ""}
                    </li>
                  ))}
                </ul>
              )}
            </article>
          ))}
        </div>
      )}

      <PermissionGate permission="risk:write">
        <section className="rounded-lg border border-slate-200 bg-white p-4">
          <h2 className="text-base font-semibold">Revision manual de riesgo</h2>
          <p className="mt-1 text-sm text-slate-600">
            Aprueba o rechaza un pago retenido en revision. La accion queda
            auditada con tu identidad.
          </p>
          {feedback ? (
            <div
              role={feedback.kind === "error" ? "alert" : "status"}
              className={`mt-3 rounded-lg border px-4 py-3 text-sm ${
                feedback.kind === "error"
                  ? "border-rose-300 bg-rose-50 text-rose-900"
                  : "border-emerald-300 bg-emerald-50 text-emerald-900"
              }`}
            >
              {feedback.message}
              {feedback.paymentId ? (
                <>
                  {" "}
                  <Link
                    to={`/payments/${encodeURIComponent(feedback.paymentId)}`}
                    className="underline underline-offset-2"
                  >
                    Ver pago
                  </Link>
                </>
              ) : null}
            </div>
          ) : null}
          <form
            onSubmit={handleReview}
            aria-label="Revision de riesgo"
            className="mt-3 grid gap-4 sm:grid-cols-3"
          >
            <div>
              <label
                htmlFor="risk-payment"
                className="block text-sm font-medium text-slate-700"
              >
                Pago
              </label>
              <input
                id="risk-payment"
                required
                value={paymentId}
                onChange={(event) => setPaymentId(event.target.value)}
                placeholder="pay_..."
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              />
            </div>
            <div>
              <label
                htmlFor="risk-decision"
                className="block text-sm font-medium text-slate-700"
              >
                Decision
              </label>
              <select
                id="risk-decision"
                value={decision}
                onChange={(event) =>
                  setDecision(event.target.value as "APPROVE" | "REJECT")
                }
                className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                <option value="APPROVE">APPROVE</option>
                <option value="REJECT">REJECT</option>
              </select>
            </div>
            <div>
              <label
                htmlFor="risk-reason"
                className="block text-sm font-medium text-slate-700"
              >
                Motivo (obligatorio)
              </label>
              <textarea
                id="risk-reason"
                required
                rows={2}
                maxLength={500}
                value={reason}
                onChange={(event) => setReason(event.target.value)}
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              />
            </div>
            <div className="sm:col-span-3">
              <button
                type="submit"
                disabled={submitting}
                className="rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 disabled:opacity-60 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
              >
                {submitting ? "Registrando..." : "Registrar revision"}
              </button>
            </div>
          </form>
        </section>
      </PermissionGate>
    </section>
  );
}
