import { useCallback, useMemo, useState, type ReactNode } from "react";

import { AuthContext, type AuthContextValue } from "./auth-context";
import {
  completeOidcLogin,
  devLogin,
  oidcConfigFromEnv,
  startOidcLogin,
} from "./oidc";
import {
  clearSession,
  loadSession,
  saveSession,
  type DashboardSession,
} from "./session";

export function AuthProvider({ children }: { children: ReactNode }) {
  const [session, setSession] = useState<DashboardSession | null>(() =>
    loadSession(),
  );

  const loginWithDevToken = useCallback(
    async (input: { tenantId: string; subject: string; roles: string[] }) => {
      const token = await devLogin(input);
      const next = saveSession(token);
      if (!next) {
        throw new Error("El token de sandbox no es valido");
      }
      setSession(next);
    },
    [],
  );

  const loginWithOidc = useCallback(async () => {
    const config = oidcConfigFromEnv();
    if (!config) {
      throw new Error("OIDC no esta configurado");
    }
    await startOidcLogin(config);
  }, []);

  const completeOidc = useCallback(async (code: string, state: string) => {
    const config = oidcConfigFromEnv();
    if (!config) {
      throw new Error("OIDC no esta configurado");
    }
    const token = await completeOidcLogin(config, code, state);
    const next = saveSession(token);
    if (!next) {
      throw new Error("El token OIDC no es valido");
    }
    setSession(next);
  }, []);

  const logout = useCallback(() => {
    clearSession();
    setSession(null);
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({
      session,
      loginWithDevToken,
      loginWithOidc,
      completeOidc,
      logout,
    }),
    [session, loginWithDevToken, loginWithOidc, completeOidc, logout],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}
