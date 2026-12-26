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

`npm run test:e2e --prefix web` ejecuta Playwright contra un Vite de prueba en el puerto `4173`, la API indicada por `E2E_API_PROXY_TARGET` (por defecto `http://127.0.0.1:18090`) y el simulador de proveedores indicado por `E2E_SIMULATOR_URL` (por defecto `http://127.0.0.1:18181`). El entorno E2E requiere:

- PostgreSQL migrado con el tenant `ten_dev` y el comercio `mer_dev`.
- Simulador de proveedores con `alpha-pay` (`NEXO_SIMULATOR_ADDR=127.0.0.1:18181`).
- API con `NEXO_AUTH_DEV_MODE=true`, `NEXO_PROVIDERS` apuntando a `alpha-pay` en el simulador y `NEXO_DEFAULT_PROVIDER_ID=alpha-pay`. El spec que abre el circuit breaker se ejecuta al final porque el breaker abierto excluye al proveedor durante la vida del proceso.
- Worker con la misma configuracion de proveedores y `NEXO_RECONCILIATION_INTERVAL_MS=100` para ejecutar los runs de conciliacion.

```bash
E2E_API_PROXY_TARGET=http://127.0.0.1:18095 \
E2E_SIMULATOR_URL=http://127.0.0.1:18181 \
PLAYWRIGHT_CHANNEL=chrome \
npm run test:e2e --prefix web
```

En CI se instala Chromium con `npx playwright install --with-deps chromium` y no se define `PLAYWRIGHT_CHANNEL`.
