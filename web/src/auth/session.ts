const STORAGE_KEY = "nexo.dashboard.session";

export interface DashboardSession {
  token: string;
  subject: string;
  tenantId: string;
  merchantId?: string;
  roles: string[];
  scopes: string[];
  expiresAt: number;
}

interface JwtPayload {
  sub?: string;
  tenant_id?: string;
  merchant_id?: string;
  roles?: string[];
  scopes?: string[];
  exp?: number;
}

function decodeBase64Url(segment: string): string {
  const padded = segment.replaceAll("-", "+").replaceAll("_", "/");
  const padding = padded.length % 4 === 0 ? "" : "=".repeat(4 - (padded.length % 4));
  return globalThis.atob(padded + padding);
}

export function parseToken(token: string): DashboardSession | null {
  const parts = token.split(".");
  if (parts.length !== 3 || !parts[1]) {
    return null;
  }
  try {
    const payload = JSON.parse(decodeBase64Url(parts[1])) as JwtPayload;
    if (!payload.sub || !payload.tenant_id || !payload.exp) {
      return null;
    }
    return {
      token,
      subject: payload.sub,
      tenantId: payload.tenant_id,
      merchantId: payload.merchant_id,
      roles: payload.roles ?? [],
      scopes: payload.scopes ?? [],
      expiresAt: payload.exp * 1000,
    };
  } catch {
    return null;
  }
}

export function isExpired(session: DashboardSession, now = Date.now()): boolean {
  return session.expiresAt <= now;
}

export function loadSession(): DashboardSession | null {
  try {
    const raw = globalThis.sessionStorage.getItem(STORAGE_KEY);
    if (!raw) {
      return null;
    }
    const session = JSON.parse(raw) as DashboardSession;
    if (!session.token || isExpired(session)) {
      globalThis.sessionStorage.removeItem(STORAGE_KEY);
      return null;
    }
    return session;
  } catch {
    return null;
  }
}

export function saveSession(token: string): DashboardSession | null {
  const session = parseToken(token);
  if (!session || isExpired(session)) {
    return null;
  }
  globalThis.sessionStorage.setItem(STORAGE_KEY, JSON.stringify(session));
  return session;
}

export function clearSession(): void {
  try {
    globalThis.sessionStorage.removeItem(STORAGE_KEY);
  } catch {
    // Storage may be unavailable in restricted browser contexts.
  }
}

export function hasRole(session: DashboardSession, role: string): boolean {
  return session.roles.includes(role);
}

export function canWritePayments(session: DashboardSession): boolean {
  return (
    session.roles.includes("admin") ||
    session.roles.includes("operator") ||
    session.scopes.includes("payments:write")
  );
}
