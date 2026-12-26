import { useMemo, type ReactNode } from "react";

import { ApiContext } from "./api-context";
import { ApiClient } from "./client";
import { loadSession } from "../auth/session";

export function ApiProvider({
  client,
  children,
}: {
  client?: ApiClient;
  children: ReactNode;
}) {
  const value = useMemo(
    () =>
      client ??
      new ApiClient({
        baseUrl: import.meta.env.VITE_API_BASE_URL ?? "",
        getToken: () => loadSession()?.token ?? null,
      }),
    [client],
  );
  return <ApiContext.Provider value={value}>{children}</ApiContext.Provider>;
}
