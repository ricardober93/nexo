# Nexo Dashboard

Dashboard de operaciones en React, TypeScript, Vite, Tailwind CSS y TanStack Query para el sandbox de Nexo. Consume exclusivamente la API versionada `/v1` con el token del usuario autenticado y no accede a la base de datos.

> Entorno sandbox: los datos son simulados y no se procesa dinero real.

## Scripts

```bash
npm ci --prefix web
npm run generate:types --prefix web   # regenera src/api/types.ts desde contracts/openapi/nexo.yaml
npm run typecheck --prefix web
npm run lint --prefix web
npm test --prefix web
npm run build --prefix web
```

En desarrollo, Vite hace proxy de `/v1`, `/_dev` y `/.well-known` hacia `VITE_API_PROXY_TARGET` (por defecto `http://localhost:8080`):

```bash
VITE_DEV_AUTH=true npm run dev --prefix web
```

## Autenticacion

- **OIDC Authorization Code + PKCE**: configura `VITE_OIDC_ISSUER`, `VITE_OIDC_CLIENT_ID`, `VITE_OIDC_SCOPE` y `VITE_OIDC_REDIRECT_URI`. El dashboard descubre los endpoints en `/.well-known/openid-configuration` y envia el token Bearer en cada llamada.
- **Sandbox local**: con `VITE_DEV_AUTH=true` se habilita el formulario que solicita un token a `/_dev/tokens` con tenant, usuario y rol (`viewer`, `operator`, `admin`). No usar en produccion.

Los roles se leen del JWT solo para la interfaz; el servidor siempre vuelve a autorizar cada llamada.

## Pruebas end-to-end

`npm run test:e2e --prefix web` ejecuta Playwright contra un Vite de prueba en el puerto `4173` y la API indicada por `E2E_API_PROXY_TARGET` (por defecto `http://127.0.0.1:18090`). La API debe usar el emisor de desarrollo (`NEXO_AUTH_DEV_MODE=true`), migrar la base de datos y arrancar con `NEXO_STUB_AUTHORIZE_OUTCOME=UNKNOWN` para que el pago de prueba quede en estado `UNKNOWN`.

```bash
E2E_API_PROXY_TARGET=http://127.0.0.1:18090 \
PLAYWRIGHT_CHANNEL=chrome \
npm run test:e2e --prefix web
```

En CI se instala Chromium con `npx --prefix web playwright install --with-deps chromium` y no se define `PLAYWRIGHT_CHANNEL`.
