import type { DashboardSession } from "./session";

const ROLE_PERMISSIONS: Record<string, string[]> = {
  admin: ["*"],
  operator: [
    "payments:read",
    "payments:write",
    "ledger:read",
    "reconciliation:read",
    "reconciliation:write",
    "webhooks:write",
    "risk:read",
    "risk:write",
    "routing:read",
    "routing:write",
  ],
  viewer: [
    "payments:read",
    "ledger:read",
    "reconciliation:read",
    "risk:read",
    "routing:read",
  ],
};

export function hasPermission(
  session: DashboardSession | null,
  permission: string,
): boolean {
  if (!session) {
    return false;
  }
  if (session.scopes.includes(permission)) {
    return true;
  }
  for (const role of session.roles) {
    const allowed = ROLE_PERMISSIONS[role];
    if (!allowed) {
      continue;
    }
    if (allowed.includes("*") || allowed.includes(permission)) {
      return true;
    }
  }
  return false;
}
