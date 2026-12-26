# Nexo

Motor de orquestacion de pagos **simulados** para portafolio. No procesa dinero real, no almacena PAN ni CVV y no es apto para produccion financiera.

- Stack: Go (net/http + Chi), PostgreSQL (pgx, sqlc, Goose), React/TypeScript, OpenAPI, Docker Compose.
- Arquitectura: monolito modular con arquitectura hexagonal por modulo (ver `docs/adr/0001-monolito-modular-hexagonal.md`).
- Planificacion: `openspec/changes/<capacidad>/` (schema `codely-spec-plan`).

## Arranque local

Requisitos: Go (version fijada en `go.mod`), Docker y, opcionalmente, `goose`, `golangci-lint` y `govulncheck`.

```bash
make up                      # levanta PostgreSQL en Docker Compose
make run                     # API en http://localhost:8080 (aplica migraciones al arrancar)
make worker                  # worker de recuperacion de operaciones pendientes
make simulator               # simulador de proveedores en http://localhost:8081
```

La API valida JWT de operador (`Authorization: Bearer <jwt>`) contra un JWKS OIDC configurable con `NEXO_AUTH_ISSUER`, `NEXO_AUTH_AUDIENCE` y `NEXO_AUTH_JWKS_URL`, y API keys de comercio con `X-API-Key: nexo_sk_...`. En local, si no se configura `NEXO_AUTH_JWKS_URL`, se activa el emisor de desarrollo (`NEXO_AUTH_DEV_MODE=true` por defecto) con `GET /.well-known/jwks.json` y `POST /_dev/tokens` para obtener un token de prueba. El tenant de desarrollo semilla es `ten_dev` con comercio `mer_dev`.

Para levantar PostgreSQL, los tres simuladores de proveedores (`alpha-pay`, `beta-pay`, `gamma-pay`), la API y el worker en Compose:

```bash
docker compose up -d --build
```

La API en Compose usa `NEXO_PROVIDERS` con las URLs internas de los simuladores y `NEXO_DEFAULT_PROVIDER_ID=alpha-pay`. Sin `NEXO_PROVIDERS`, la API y el worker usan el stub en memoria para pruebas locales.

Si el puerto 5432 esta ocupado, usa otro puerto: `NEXO_POSTGRES_PORT=55432 make up` y `POSTGRES_PORT=55432 make run`.

### Nota para Testcontainers

Las pruebas de integracion usan Testcontainers y necesitan acceso al daemon de Docker. Con Colima o un Docker context no estandar, exporta antes de `make test`:

```bash
export DOCKER_HOST="unix://${HOME}/.colima/default/docker.sock"
export TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE="/var/run/docker.sock"
```

```bash
TOKEN=$(curl -s -X POST http://localhost:8080/_dev/tokens \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"ten_dev","subject":"dev","roles":["admin"]}' \
  | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>console.log(JSON.parse(s).token))')

curl -s http://localhost:8080/v1/payments \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: demo-create-1' \
  -d '{"merchant_id":"mer_dev","amount":{"minor_units":100000,"currency":"EUR"},"reference":"order-123"}'

curl -s -X POST http://localhost:8080/v1/payments/<payment_id>/authorize \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Idempotency-Key: demo-auth-1'
```

La gestion de API keys de comercio es solo para rol `admin`: `POST /v1/api-keys`, `GET /v1/api-keys` y `DELETE /v1/api-keys/{id}`. El secreto se muestra una sola vez; despues se usa con `X-API-Key`.

El tenant se deriva siempre del principal autenticado: un `tenant_id` distinto en el cuerpo o la query se rechaza con 400, los recursos de otro tenant responden 404 y las tablas con datos de tenant tienen RLS con `SET LOCAL app.tenant_id` por transaccion (`WithinTenantTx`). Los limites de tasa en proceso se configuran con `NEXO_RATE_LIMIT_REQUESTS` (por tenant, 600 por defecto), `NEXO_RATE_LIMIT_API_KEY_REQUESTS` (por API key; si no se define usa el limite de tenant) y `NEXO_RATE_LIMIT_WINDOW_MS` (60000 por defecto); al excederlos se responde 429 con `Retry-After`, `X-RateLimit-Limit` y `X-RateLimit-Remaining`. Los logs y errores redactan `Authorization`, `X-API-Key`, tokens JWT y secretos `nexo_sk_...`.

Al capturar un pago, la transaccion confirma el pago y su asiento contable de partida doble: debito a la cuenta de clearing del proveedor por el importe capturado, credito al pasivo del comercio por el neto y credito a la comision de la plataforma. Los asientos y postings son inmutables y cualquier correccion se hace con un asiento de reversion que referencia al original; las tablas `ledger_*` tambien tienen RLS por tenant. La comision se configura con `NEXO_CAPTURE_FEE_BPS` (300 puntos basicos = 3% por defecto), `NEXO_CAPTURE_FEE_FIXED_MINOR` (0 por defecto) y `NEXO_CAPTURE_FEE_OVERRIDES`, un JSON con reglas por tenant y/o proveedor, por ejemplo `[{"tenant_id":"ten_dev","provider_id":"alpha-pay","bps":250,"fixed_minor":10}]`; la regla mas especifica gana y `bps` es obligatorio en cada override. Cada reembolso liquidado registra un asiento compensatorio que debita el pasivo del comercio por el neto, debita la comision de la plataforma en proporcion al importe reembolsado (reversando el resto en el ultimo reembolso) y acredita el clearing del proveedor. Los asientos se consultan con `GET /v1/ledger/entries?account_id=&payment_id=&source_id=&from=&to=&cursor=&limit=` usando JWT o una API key con scope `ledger:read`.

Los reembolsos parciales y totales se solicitan con `POST /v1/payments/{id}/refunds` (requiere `Idempotency-Key`), se consultan con `GET /v1/payments/{id}/refunds` y `GET /v1/refunds/{id}`, reservan el importe de forma atomica antes de llamar al proveedor, conservan la reserva cuando el resultado es `UNKNOWN` y registran el asiento compensatorio y el evento `payment.partially_refunded.v1` o `payment.refunded.v1` en el outbox dentro de la misma transaccion que liquida el reembolso. El worker consulta el estado en el proveedor con la clave estable del reembolso para liquidar o liberar reservas `PROCESSING` y `UNKNOWN` (reintentando con la misma clave si el proveedor no conoce un reembolso en `PROCESSING`), la liquidacion no se cancela si el cliente desconecta tras reservar y la comision a revertir se lee del asiento de captura ya publicado, no de la configuracion vigente. `PaymentService.ResolveFromEvidence` expone el contrato `PaymentResolver` para la evidencia `REFUND_SETTLED`/`REFUND_FAILED` de reconciliacion.

## SDK y documentacion para desarrolladores

El contrato HTTP vive en `contracts/openapi/nexo.yaml` y se valida con Redocly (`npm run lint:openapi --prefix sdk/typescript`). El SDK de TypeScript esta en `sdk/typescript` (paquete `@nexo/sandbox-sdk`, version independiente con changelog):

```bash
npm ci --prefix sdk/typescript
npm test --prefix sdk/typescript
NEXO_API_PORT=8080 swift scripts/run-sdk-example.swift
```

El ejemplo `examples/typescript/capture-payment.ts` crea, autoriza, consulta y captura un pago contra el sandbox usando el SDK. Las guias de sandbox, idempotencia, errores RFC 9457, pagos UNKNOWN y webhooks con verificacion de firma estan en `docs/guides/`. Las pruebas de contrato OpenAPI estan en `tests/contract/openapi_test.go` y las del SDK contra la API sandbox en `tests/integration/sdk_contract_test.go` y `sdk/typescript/test/`.

## Dashboard de operaciones

El dashboard esta en `web/` (React, TypeScript, Vite, Tailwind CSS y TanStack Query). Consume solo la API `/v1`, usa OIDC Authorization Code + PKCE y muestra un aviso permanente de entorno sandbox; en local se puede habilitar el login de desarrollo con `VITE_DEV_AUTH=true`:

```bash
npm ci --prefix web
npm run generate:types --prefix web
npm run typecheck --prefix web
npm run lint --prefix web
npm test --prefix web
npm run build --prefix web
```

La API expone `GET /v1/payments` con filtros (`status`, `merchant_id`, `created_from`, `created_to`) y paginacion por cursor, y `GET /v1/payments/{id}/timeline` con transiciones, intentos, operaciones de proveedor, asientos contables, entregas de webhook y decision de ruteo del pago, siempre acotados al tenant autenticado. Las pruebas end-to-end de Playwright estan en `web/e2e/` y se documentan en `web/README.md`.

## Guia visual y entrevistas

La explicacion visual de la arquitectura, los flujos de pago, ledger, idempotencia, outbox, seguridad, observabilidad y calidad, junto con un banco de preguntas y respuestas de entrevista, esta en `docs/guides/guia-visual-y-entrevistas.md`.

## Verificacion

```bash
make verify
```

Ejecuta formato, `go vet`, pruebas con `-race` (incluye arquitectura e integracion con Testcontainers), `golangci-lint` y `govulncheck`.

## Estructura

```text
cmd/api/                 # entrada HTTP
cmd/worker/              # trabajos en segundo plano
cmd/provider-simulator/  # simulador de proveedores (alpha-pay, beta-pay, gamma-pay)
internal/
  payments/              # dominio, aplicacion y adaptadores de pagos
  ledger/                # libro mayor de partida doble inmutable y comisiones
  providers/             # puerto de proveedor y stub
  identity/              # JWT/JWKS, API keys, RBAC y auditoria
  platform/              # infraestructura tecnica
migrations/              # migraciones Goose
contracts/openapi/       # contrato HTTP
sdk/typescript/          # SDK tipado, changelog y pruebas
web/                     # dashboard React y pruebas unitarias/e2e
examples/typescript/     # ejemplo ejecutable de captura
tests/{architecture,contract,integration}/
docs/{adr,architecture,guides,runbooks}/
openspec/                # propuestas y specs
```
