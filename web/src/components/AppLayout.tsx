import { Link, NavLink, Outlet, useNavigate } from "react-router-dom";

import { useAuth } from "../auth/auth-context";
import { SandboxBanner } from "./SandboxBanner";

export function AppLayout() {
  const { session, logout } = useAuth();
  const navigate = useNavigate();

  function handleLogout() {
    logout();
    navigate("/login", { replace: true });
  }

  return (
    <div className="min-h-screen bg-slate-50">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:absolute focus:left-2 focus:top-2 focus:z-50 focus:rounded focus:bg-white focus:px-3 focus:py-2"
      >
        Saltar al contenido
      </a>
      <SandboxBanner />
      <header className="border-b border-slate-200 bg-white">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-3 px-4 py-3">
          <div className="flex items-center gap-6">
            <Link to="/payments" className="text-lg font-bold tracking-tight">
              Nexo
            </Link>
            <nav
              aria-label="Navegacion principal"
              className="flex flex-wrap items-center gap-1"
            >
              {[
                { to: "/payments", label: "Pagos" },
                { to: "/ledger", label: "Ledger" },
                { to: "/reconciliation", label: "Conciliacion" },
                { to: "/providers", label: "Proveedores" },
                { to: "/webhooks", label: "Webhooks" },
                { to: "/risk", label: "Riesgo" },
              ].map((item) => (
                <NavLink
                  key={item.to}
                  to={item.to}
                  className={({ isActive }) =>
                    `rounded px-2 py-1 text-sm font-medium focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500 ${
                      isActive
                        ? "bg-slate-900 text-white"
                        : "text-slate-700 hover:bg-slate-100 hover:text-slate-950"
                    }`
                  }
                >
                  {item.label}
                </NavLink>
              ))}
            </nav>
          </div>
          {session ? (
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <span className="text-slate-700">
                {session.subject} · {session.tenantId}
              </span>
              <span className="rounded-full border border-slate-300 bg-slate-100 px-2 py-0.5 text-xs font-medium text-slate-700">
                {session.roles.join(", ") || "sin rol"}
              </span>
              <button
                type="button"
                onClick={handleLogout}
                className="rounded-md border border-slate-300 px-2.5 py-1 text-sm font-medium text-slate-800 hover:bg-slate-100 focus:outline-none focus-visible:ring-2 focus-visible:ring-slate-500"
              >
                Cerrar sesion
              </button>
            </div>
          ) : null}
        </div>
      </header>
      <main id="main-content" className="mx-auto max-w-7xl px-4 py-6">
        <Outlet />
      </main>
    </div>
  );
}
