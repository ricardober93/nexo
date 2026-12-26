import { createContext, useContext } from "react";

import type { DashboardSession } from "./session";

export interface AuthContextValue {
  session: DashboardSession | null;
  loginWithDevToken: (input: {
    tenantId: string;
    subject: string;
    roles: string[];
  }) => Promise<void>;
  loginWithOidc: () => Promise<void>;
  completeOidc: (code: string, state: string) => Promise<void>;
  logout: () => void;
}

export const AuthContext = createContext<AuthContextValue | null>(null);

export function useAuth(): AuthContextValue {
  const value = useContext(AuthContext);
  if (!value) {
    throw new Error("useAuth must be used within AuthProvider");
  }
  return value;
}
