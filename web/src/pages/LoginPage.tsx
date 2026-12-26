import { useState, type FormEvent } from "react";
import { useLocation, useNavigate } from "react-router-dom";

import { useAuth } from "../auth/auth-context";
import { oidcConfigFromEnv } from "../auth/oidc";

export function LoginPage() {
  const { loginWithDevToken, loginWithOidc } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const oidcConfig = oidcConfigFromEnv();
  const devAuthEnabled = import.meta.env.VITE_DEV_AUTH === "true";
  const [tenantId, setTenantId] = useState("ten_dev");
  const [subject, setSubject] = useState("viewer");
  const [role, setRole] = useState("viewer");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  const from =
    (location.state as { from?: { pathname?: string } } | null)?.from
      ?.pathname ?? "/payments";

  async function handleDevLogin(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      await loginWithDevToken({ tenantId, subject, roles: [role] });
      navigate(from, { replace: true });
    } catch (err) {
      setError(err instanceof Error ? err.message : "Error de autenticacion");
    } finally {
      setSubmitting(false);
    }
  }

  async function handleOidcLogin() {
    setError(null);
    try {
      await loginWithOidc();
    } catch (err) {
      setError(err instanceof Error ? err.message : "Error de autenticacion");
    }
  }

  return (
    <main className="mx-auto flex min-h-screen max-w-md flex-col justify-center px-4 py-10">
      <div className="rounded-lg border border-slate-200 bg-white p-6 shadow-sm">
        <h1 className="text-xl font-bold">Nexo Dashboard</h1>
        <p className="mt-1 text-sm text-slate-600">
          Inicia sesion para investigar pagos del sandbox.
        </p>

        {oidcConfig ? (
          <div className="mt-6">
            <button
              type="button"
              onClick={handleOidcLogin}
              className="w-full rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
            >
              Iniciar sesion con OIDC
            </button>
          </div>
        ) : null}

        {devAuthEnabled ? (
          <form onSubmit={handleDevLogin} className="mt-6 space-y-4">
            <div>
              <h2 className="text-sm font-semibold text-slate-900">
                Sandbox local (token de desarrollo)
              </h2>
              <p className="mt-1 text-xs text-slate-600">
                Solo disponible con el emisor de desarrollo habilitado.
              </p>
            </div>
            <div>
              <label
                htmlFor="tenant_id"
                className="block text-sm font-medium text-slate-700"
              >
                Tenant
              </label>
              <input
                id="tenant_id"
                name="tenant_id"
                value={tenantId}
                onChange={(event) => setTenantId(event.target.value)}
                required
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              />
            </div>
            <div>
              <label
                htmlFor="subject"
                className="block text-sm font-medium text-slate-700"
              >
                Usuario
              </label>
              <input
                id="subject"
                name="subject"
                value={subject}
                onChange={(event) => setSubject(event.target.value)}
                required
                className="mt-1 w-full rounded-md border border-slate-300 px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              />
            </div>
            <div>
              <label
                htmlFor="role"
                className="block text-sm font-medium text-slate-700"
              >
                Rol
              </label>
              <select
                id="role"
                name="role"
                value={role}
                onChange={(event) => setRole(event.target.value)}
                className="mt-1 w-full rounded-md border border-slate-300 bg-white px-3 py-2 text-sm focus:border-slate-500 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                <option value="viewer">viewer</option>
                <option value="operator">operator</option>
                <option value="admin">admin</option>
              </select>
            </div>
            <button
              type="submit"
              disabled={submitting}
              className="w-full rounded-md bg-slate-900 px-3 py-2 text-sm font-medium text-white hover:bg-slate-700 disabled:opacity-60 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 focus-visible:ring-offset-2"
            >
              {submitting ? "Entrando..." : "Entrar al sandbox"}
            </button>
          </form>
        ) : null}

        {!oidcConfig && !devAuthEnabled ? (
          <p className="mt-6 rounded-md border border-amber-300 bg-amber-50 p-3 text-sm text-amber-900">
            Configura VITE_OIDC_ISSUER y VITE_OIDC_CLIENT_ID, o habilita
            VITE_DEV_AUTH=true solo en sandbox local.
          </p>
        ) : null}

        {error ? (
          <p role="alert" className="mt-4 text-sm text-rose-700">
            {error}
          </p>
        ) : null}
      </div>
    </main>
  );
}
