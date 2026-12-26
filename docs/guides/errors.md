# Errores y problemas RFC 9457

La API responde los errores con `Content-Type: application/problem+json` y el formato RFC 9457:

```json
{
  "type": "https://nexo.dev/problems/state-conflict",
  "title": "Invalid state transition",
  "status": 409,
  "detail": "payment cannot be authorized from status AUTHORIZED",
  "instance": "/v1/payments/pay_01/authorize",
  "code": "STATE_CONFLICT"
}
```

`type` deriva del `code` en minusculas y con guiones (`IDEMPOTENCY_KEY_REUSED` -> `https://nexo.dev/problems/idempotency-key-reused`). `code` es estable para logica de cliente; `title` y `detail` son texto legible y pueden variar.

## Catalogo de problemas

| HTTP | `code` | Causa tipica | Accion recomendada |
| --- | --- | --- | --- |
| 400 | `INVALID_REQUEST` | JSON mal formado, parametro o cursor invalido, rango de fechas invertido | Corrige la peticion; no reintentes sin cambios. |
| 400, 422 | `VALIDATION_ERROR` | Campo obligatorio ausente, importe o moneda invalidos, comercio inexistente, `Idempotency-Key` ausente o invalida | Corrige los datos; revisa `detail`. |
| 401 | `UNAUTHORIZED` | Credencial ausente, JWT caducado o API key invalida | Renueva la credencial y reintenta. |
| 403 | `FORBIDDEN` | La credencial no tiene el rol o scope requerido | Usa una credencial con el permiso adecuado; no reintentes. |
| 404 | `NOT_FOUND` | El recurso no existe o pertenece a otro tenant | Verifica el identificador y el tenant; no reintentes. |
| 409 | `IDEMPOTENCY_KEY_REUSED` | La misma `Idempotency-Key` se uso antes con otro payload | No reintentes con la misma clave; corrige el payload o genera una clave nueva para otra operacion. |
| 409 | `STATE_CONFLICT` | Transicion de estado invalida, conflicto de reembolso o revision de riesgo, modificacion concurrente o ningun proveedor elegible | Consulta el recurso (`GET /v1/payments/{id}`, intentos o reembolsos) y decide la siguiente accion; no reintentes a ciegas. |
| 422 | `RISK_DENIED` | La politica de riesgo activa denego la autorizacion | Revisa `detail` con las reglas incumplidas; no reintentes la misma operacion sin corregirla. |
| 422 | `DESTINATION_NOT_ALLOWED` | URL de webhook no permitida (HTTP, red privada, loopback, metadata o redireccion no segura) | Usa una URL HTTPS publica valida. |
| 429 | `RATE_LIMITED` | Se excedio el limite de tasa del tenant o de la API key | Espera `Retry-After` segundos; el SDK expone `RateLimitError.retryAfterSeconds`. |
| 500 | `INTERNAL_ERROR` | Error inesperado del servidor | Puedes reintentar de forma segura con la misma `Idempotency-Key` en operaciones idempotentes; si persiste, reporta con el `instance`. |
| 503 | `NOT_READY` | La sonda `/readyz` no puede alcanzar PostgreSQL | Reintenta cuando el servicio este listo. |

Ademas de `Retry-After`, las respuestas `429` incluyen `X-RateLimit-Limit` y `X-RateLimit-Remaining`.

## Errores tipados del SDK

El SDK traduce el problema a una jerarquia que expone `problem` (objeto RFC 9457) y `status`:

- `NexoError`: clase base para el resto de errores.
- `IdempotencyConflictError`: `409` con `IDEMPOTENCY_KEY_REUSED`.
- `ConflictError`: `409` con `STATE_CONFLICT`.
- `ValidationError`: `400` o `422`, incluido `RISK_DENIED`.
- `RateLimitError`: `429`, con `retryAfterSeconds`.
- `NotFoundError`: `404`.
- `AuthenticationError`: `401` o `403`.

```ts
import {
  NexoClient,
  IdempotencyConflictError,
  RateLimitError,
  ValidationError,
} from "@nexo/sandbox-sdk";

const client = new NexoClient({
  baseUrl: "http://localhost:8080",
  accessToken: process.env.NEXO_ACCESS_TOKEN,
});

try {
  await client.payments.authorize("pay_01");
} catch (error) {
  if (error instanceof RateLimitError) {
    console.warn(`Reintenta en ${error.retryAfterSeconds}s`);
  } else if (error instanceof IdempotencyConflictError) {
    console.error("Clave reutilizada con otro payload", error.problem.code);
  } else if (error instanceof ValidationError) {
    console.error("Datos invalidos", error.problem.detail);
  } else {
    throw error;
  }
}
```

El SDK no reintenta `409` ni `422`; solo reintenta errores de red o `5xx` y reutiliza la misma `Idempotency-Key` (ver [Idempotencia](idempotency.md)).
