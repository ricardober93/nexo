import { useEffect, useRef, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";

import { useAuth } from "../auth/auth-context";

export function AuthCallbackPage() {
  const { completeOidc } = useAuth();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const code = searchParams.get("code");
  const state = searchParams.get("state");
  const [error, setError] = useState<string | null>(() =>
    code && state ? null : "La respuesta OIDC no incluye code y state",
  );
  const started = useRef(false);

  useEffect(() => {
    if (started.current || !code || !state) {
      return;
    }
    started.current = true;
    let active = true;
    completeOidc(code, state)
      .then(() => navigate("/payments", { replace: true }))
      .catch((err: unknown) => {
        if (active) {
          setError(err instanceof Error ? err.message : "Error OIDC");
        }
      });
    return () => {
      active = false;
    };
  }, [code, state, completeOidc, navigate]);

  return (
    <main className="mx-auto flex min-h-screen max-w-md flex-col justify-center px-4 py-10">
      <div className="rounded-lg border border-slate-200 bg-white p-6 shadow-sm">
        <h1 className="text-lg font-semibold">Completando inicio de sesion</h1>
        {error ? (
          <p role="alert" className="mt-3 text-sm text-rose-700">
            {error}
          </p>
        ) : (
          <p className="mt-2 text-sm text-slate-600">
            Verificando la respuesta del proveedor OIDC...
          </p>
        )}
      </div>
    </main>
  );
}
