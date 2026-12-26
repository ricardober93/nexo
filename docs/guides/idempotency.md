# Idempotencia

Las mutaciones financieras de Nexo aceptan el encabezado `Idempotency-Key`: una cadena ASCII visible de 1 a 255 caracteres, unica por tenant y operacion. La API exige y persiste la clave en `POST /v1/payments`, `POST /v1/payments/{id}/authorize` y `POST /v1/payments/{id}/refunds`; el SDK envia una clave generada en las operaciones `POST` que expone.

## Cuando generar la clave

- Una clave nueva por **operacion logica**: una creacion de pago, una autorizacion concreta o un reembolso concreto.
- No reutilices la misma clave para un payload distinto ni para otro pago u operacion.
- Si implementas reintentos manuales de red o de respuestas 5xx, reutiliza exactamente la misma clave y el mismo payload.
- Para una operacion nueva (por ejemplo, un segundo reembolso parcial) genera una clave nueva.

El SDK lo hace automaticamente: si no pasas `idempotencyKey`, genera un UUID por operacion logica y lo reutiliza en sus reintentos automaticos de red o 5xx. Puedes fijar tu propia clave o factoria:

```ts
import { NexoClient, IdempotencyConflictError } from "@nexo/sandbox-sdk";

const client = new NexoClient({
  baseUrl: "http://localhost:8080",
  accessToken: process.env.NEXO_ACCESS_TOKEN,
  idempotencyKeyFactory: () => crypto.randomUUID(),
});

try {
  const payment = await client.payments.create(
    {
      merchant_id: "mer_dev",
      amount: { minor_units: 2500, currency: "EUR" },
      reference: "order-123",
    },
    { idempotencyKey: "order-123-create-v1" },
  );
  console.log(payment.id, payment.status);
} catch (error) {
  if (error instanceof IdempotencyConflictError) {
    console.error("La clave ya se uso con otro payload:", error.problem.detail);
  } else {
    throw error;
  }
}
```

## Reintentos y respuestas

- Misma clave y mismo payload: la API devuelve la respuesta original (mismo codigo, `Content-Type` y cuerpo) sin crear otro pago, intento o reembolso. Si la operacion original aun esta en curso, responde `202` con el recurso para que lo consultes.
- Misma clave y payload distinto: `409` con `code: "IDEMPOTENCY_KEY_REUSED"`. El SDK lanza `IdempotencyConflictError`. **No reintentes** esta peticion con la misma clave; corrige el payload o usa una clave nueva para una operacion nueva.
- Conflicto de estado (`409` con `code: "STATE_CONFLICT"`): el recurso ya no admite esa transicion (por ejemplo, autorizar un pago ya autorizado o capturar un pago `UNKNOWN`). El SDK lanza `ConflictError` y **no lo reintenta**; consulta el recurso antes de decidir.
- Validacion (`400` o `422`): el SDK lanza `ValidationError` y no lo reintenta.
- Limite de tasa (`429`): el SDK lanza `RateLimitError` con `retryAfterSeconds` leido de `Retry-After`; espera ese tiempo antes de reintentar manualmente.
- Errores de red o `5xx`: el SDK reintenta automaticamente hasta dos veces con la misma clave y el mismo payload. Si agotas los reintentos, recibes el error tipado o la excepcion de red.

La clave se conserva por tenant y operacion; no se comparte entre tenants. Para el detalle de codigos y acciones recomendadas, consulta [Errores y problemas RFC 9457](errors.md).
