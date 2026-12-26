# Guia del sandbox

Nexo es un motor de orquestacion de pagos **simulados** para portafolio. No procesa dinero real, no almacena PAN ni CVV y no debe usarse con datos de clientes reales. Todos los proveedores (`alpha-pay`, `beta-pay`, `gamma-pay` o el stub en memoria) son simuladores.

## Entorno

Requisitos: Docker, Go (version fijada en `go.mod`) y Node.js 22 o superior para el SDK.

```bash
docker compose up -d --build
curl -s http://localhost:8080/readyz
```

Si cambias los puertos por defecto, usa las mismas variables al levantar el stack y al ejecutar ejemplos o pruebas:

```bash
NEXO_POSTGRES_PORT=55432 NEXO_API_PORT=18080 docker compose up -d --build
```

La API en Compose usa `NEXO_PROVIDERS` con `alpha-pay` como proveedor por defecto. Sin `NEXO_PROVIDERS`, la API y el worker usan el stub en memoria. El emisor de tokens de desarrollo solo esta activo con `NEXO_AUTH_DEV_MODE=true` (valor por defecto en local) y expone `POST /_dev/tokens` y `GET /.well-known/jwks.json`.

## Credenciales

### Token de desarrollo (operador)

La migracion de desarrollo crea el tenant `ten_dev` y el comercio `mer_dev`. Para emitir un JWT de desarrollo:

```bash
curl -s -X POST http://localhost:8080/_dev/tokens \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"ten_dev","subject":"dev","roles":["admin"]}'
```

Usa el campo `token` como `Authorization: Bearer <token>`. El token caduca en una hora por defecto (`expires_in_seconds` permite ajustarlo). Este mecanismo es solo para sandbox local.

### API key de comercio

Un operador con rol `admin` crea API keys con `POST /v1/api-keys`; el secreto se muestra una sola vez y despues se envia en `X-API-Key: nexo_sk_...`:

```bash
curl -s -X POST http://localhost:8080/v1/api-keys \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"merchant_id":"mer_dev","name":"sdk-local","scopes":["payments:read","payments:write","ledger:read"]}'
```

Los scopes disponibles incluyen `payments:read`, `payments:write`, `ledger:read`, `reconciliation:read`, `reconciliation:write`, `webhooks:write`, `risk:read`, `risk:write`, `routing:read` y `routing:write`. El tenant siempre se deriva de la credencial autenticada.

## SDK de TypeScript

El SDK vive en `sdk/typescript` y se instala en local (no se publica en un registro publico en esta fase):

```bash
npm ci --prefix sdk/typescript
npm run build --prefix sdk/typescript
```

```ts
import { NexoClient } from "@nexo/sandbox-sdk";

const client = new NexoClient({
  baseUrl: "http://localhost:8080",
  accessToken: process.env.NEXO_ACCESS_TOKEN,
  // o apiKey: process.env.NEXO_API_KEY,
});
```

El SDK genera una `Idempotency-Key` por operacion logica, la reutiliza en reintentos de red o 5xx y expone errores tipados (ver `errors.md` e `idempotency.md`).

## Ejemplo ejecutable

El ejemplo `examples/typescript/capture-payment.ts` crea un pago, lo autoriza, lo consulta y lo captura contra el sandbox. El script `scripts/run-sdk-example.swift` espera a la API, siembra un tenant y un comercio de ejemplo, emite un token de desarrollo y ejecuta el ejemplo:

```bash
swift scripts/run-sdk-example.swift
# con puertos alternativos:
NEXO_API_PORT=18080 swift scripts/run-sdk-example.swift
```

Tambien puedes ejecutar solo el ejemplo con un token y un comercio existentes:

```bash
NEXO_BASE_URL=http://localhost:8080 \
NEXO_ACCESS_TOKEN=<token> \
NEXO_MERCHANT_ID=mer_dev \
npm run example:capture --prefix sdk/typescript
```

## Datos simulados

- Los importes se envian en unidades menores enteras (`minor_units`, `int64`) con moneda ISO 4217 de tres letras mayusculas (`EUR`, `USD`, etc.). Nunca se usa `float64`.
- Los proveedores simulados aceptan las operaciones `AUTHORIZE`, `CAPTURE`, `CANCEL` y `REFUND` para las monedas y limites configurados en Compose.
- Los webhooks solo se entregan a destinos HTTPS publicos; para pruebas locales puedes habilitar destinos privados con `NEXO_WEBHOOK_ALLOW_PRIVATE=true` en la API.
- Los eventos confirmados que pueden entregarse como webhook son `payment.authorized.v1`, `payment.captured.v1`, `payment.failed.v1`, `payment.canceled.v1`, `payment.partially_refunded.v1` y `payment.refunded.v1`.

## Siguientes pasos

- [Idempotencia](idempotency.md)
- [Errores y problemas RFC 9457](errors.md)
- [Pagos UNKNOWN y respuestas 202](unknown-payments.md)
- [Webhooks y verificacion de firma](webhooks.md)
