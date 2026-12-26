import type { ReactNode } from "react";

import { useAuth } from "../auth/auth-context";
import { hasPermission } from "../auth/permissions";

export function PermissionGate({
  permission,
  children,
}: {
  permission: string;
  children: ReactNode;
}) {
  const { session } = useAuth();
  if (!hasPermission(session, permission)) {
    return null;
  }
  return <>{children}</>;
}
