export interface OidcConfig {
  issuer: string;
  clientId: string;
  scope: string;
  redirectUri: string;
}

const PKCE_KEY = "nexo.dashboard.oidc";

interface PendingOidc {
  verifier: string;
  state: string;
}

interface DiscoveryDocument {
  authorization_endpoint: string;
  token_endpoint: string;
}

interface TokenResponse {
  access_token?: string;
  id_token?: string;
}

function base64Url(bytes: Uint8Array): string {
  let binary = "";
  for (const byte of bytes) {
    binary += String.fromCharCode(byte);
  }
  return globalThis
    .btoa(binary)
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replaceAll("=", "");
}

function randomString(length = 32): string {
  const bytes = new Uint8Array(length);
  globalThis.crypto.getRandomValues(bytes);
  return base64Url(bytes);
}

async function challengeFor(verifier: string): Promise<string> {
  const digest = await globalThis.crypto.subtle.digest(
    "SHA-256",
    new TextEncoder().encode(verifier),
  );
  return base64Url(new Uint8Array(digest));
}

export function oidcConfigFromEnv(): OidcConfig | null {
  const issuer = import.meta.env.VITE_OIDC_ISSUER?.trim();
  const clientId = import.meta.env.VITE_OIDC_CLIENT_ID?.trim();
  if (!issuer || !clientId) {
    return null;
  }
  const redirectUri =
    import.meta.env.VITE_OIDC_REDIRECT_URI?.trim() ||
    `${globalThis.location.origin}/auth/callback`;
  return {
    issuer: issuer.replace(/\/$/, ""),
    clientId,
    scope: import.meta.env.VITE_OIDC_SCOPE?.trim() || "openid profile",
    redirectUri,
  };
}

async function discover(config: OidcConfig): Promise<DiscoveryDocument> {
  const response = await fetch(
    `${config.issuer}/.well-known/openid-configuration`,
  );
  if (!response.ok) {
    throw new Error("No se pudo cargar la configuracion OIDC");
  }
  return (await response.json()) as DiscoveryDocument;
}

export async function startOidcLogin(config: OidcConfig): Promise<void> {
  const discovery = await discover(config);
  const verifier = randomString(48);
  const state = randomString(24);
  const pending: PendingOidc = { verifier, state };
  globalThis.sessionStorage.setItem(PKCE_KEY, JSON.stringify(pending));
  const params = new URLSearchParams({
    response_type: "code",
    client_id: config.clientId,
    redirect_uri: config.redirectUri,
    scope: config.scope,
    state,
    code_challenge: await challengeFor(verifier),
    code_challenge_method: "S256",
  });
  globalThis.location.assign(
    `${discovery.authorization_endpoint}?${params.toString()}`,
  );
}

export async function completeOidcLogin(
  config: OidcConfig,
  code: string,
  state: string,
): Promise<string> {
  const raw = globalThis.sessionStorage.getItem(PKCE_KEY);
  globalThis.sessionStorage.removeItem(PKCE_KEY);
  if (!raw) {
    throw new Error("Sesion OIDC pendiente no encontrada");
  }
  const pending = JSON.parse(raw) as PendingOidc;
  if (pending.state !== state) {
    throw new Error("El estado OIDC no coincide");
  }
  const discovery = await discover(config);
  const body = new URLSearchParams({
    grant_type: "authorization_code",
    code,
    redirect_uri: config.redirectUri,
    client_id: config.clientId,
    code_verifier: pending.verifier,
  });
  const response = await fetch(discovery.token_endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body,
  });
  if (!response.ok) {
    throw new Error("No se pudo intercambiar el codigo OIDC");
  }
  const tokens = (await response.json()) as TokenResponse;
  const token = tokens.access_token ?? tokens.id_token;
  if (!token) {
    throw new Error("La respuesta OIDC no contiene un token");
  }
  return token;
}

export async function devLogin(input: {
  tenantId: string;
  subject: string;
  roles: string[];
}): Promise<string> {
  const response = await fetch("/_dev/tokens", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      tenant_id: input.tenantId,
      subject: input.subject,
      roles: input.roles,
    }),
  });
  if (!response.ok) {
    throw new Error("No se pudo obtener el token de sandbox");
  }
  const payload = (await response.json()) as { token?: string };
  if (!payload.token) {
    throw new Error("La respuesta de sandbox no contiene un token");
  }
  return payload.token;
}
