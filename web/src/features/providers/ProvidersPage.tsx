import { useQuery } from "@tanstack/react-query";

import { useApiClient } from "../../api/api-context";
import { ApiProblemError } from "../../api/client";
import { EmptyState } from "../../components/EmptyState";
import { ErrorState } from "../../components/ErrorState";

function errorMessage(error: unknown): string {
  if (error instanceof ApiProblemError) {
    return `${error.problem.title}: ${error.problem.detail}`;
  }
  return error instanceof Error ? error.message : "Error inesperado";
}

const BREAKER_STYLES: Record<string, string> = {
  CLOSED: "border-emerald-300 bg-emerald-50 text-emerald-900",
  HALF_OPEN: "border-amber-300 bg-amber-50 text-amber-900",
  OPEN: "border-rose-400 bg-rose-50 text-rose-900",
};

export function ProvidersPage() {
  const client = useApiClient();
  const query = useQuery({
    queryKey: ["providers-health"],
    queryFn: () => client.listProvidersHealth(),
    refetchInterval: 5000,
  });

  const providers = query.data ?? [];

  return (
    <section aria-labelledby="providers-title" className="space-y-5">
      <div>
        <h1 id="providers-title" className="text-2xl font-bold tracking-tight">
          Proveedores
        </h1>
        <p className="mt-1 text-sm text-slate-600">
          Salud observada y estado del circuit breaker de cada proveedor
          simulado.
        </p>
      </div>

      {query.isPending ? (
        <p role="status" className="text-sm text-slate-600">
          Cargando salud de proveedores...
        </p>
      ) : query.isError ? (
        <ErrorState
          message={errorMessage(query.error)}
          onRetry={() => {
            void query.refetch();
          }}
        />
      ) : providers.length === 0 ? (
        <EmptyState
          title="No hay proveedores configurados"
          description="Configura NEXO_PROVIDERS para ver la salud de los proveedores."
        />
      ) : (
        <div className="grid gap-4 md:grid-cols-2">
          {providers.map((provider) => (
            <article
              key={provider.providerId}
              data-provider-id={provider.providerId}
              data-breaker-state={provider.breakerState}
              className="rounded-lg border border-slate-200 bg-white p-4"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <h2 className="font-mono text-base font-semibold">
                  {provider.providerId}
                </h2>
                <div className="flex items-center gap-2">
                  <span
                    className={`rounded-full border px-2 py-0.5 text-xs font-semibold ${
                      provider.healthy
                        ? "border-emerald-300 bg-emerald-50 text-emerald-900"
                        : "border-rose-300 bg-rose-50 text-rose-900"
                    }`}
                  >
                    {provider.healthy ? "Saludable" : "No saludable"}
                  </span>
                  <span
                    className={`rounded-full border px-2 py-0.5 text-xs font-semibold ${
                      BREAKER_STYLES[provider.breakerState] ??
                      "border-slate-300 bg-slate-100 text-slate-800"
                    }`}
                  >
                    {provider.breakerState}
                  </span>
                </div>
              </div>
              <p className="mt-2 text-sm text-slate-700">{provider.reason}</p>
              <dl className="mt-3 grid grid-cols-2 gap-3 text-sm">
                <div>
                  <dt className="text-slate-500">Tasa de exito</dt>
                  <dd className="font-medium">
                    {(provider.successRate * 100).toFixed(1)}%
                  </dd>
                </div>
                <div>
                  <dt className="text-slate-500">Latencia p95</dt>
                  <dd className="font-medium">{provider.latencyP95Ms} ms</dd>
                </div>
              </dl>
            </article>
          ))}
        </div>
      )}
    </section>
  );
}
