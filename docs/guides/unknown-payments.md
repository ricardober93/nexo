# Pagos UNKNOWN y respuestas 202

## Que significa 202

Una respuesta `202 Accepted` indica que la peticion fue aceptada pero la operacion **no tiene un resultado definitivo todavia**. En Nexo puede aparecer en:

- `POST /v1/payments/{id}/authorize`, `capture` o `cancel`: el pago queda en `PROCESSING` o `UNKNOWN`, o una solicitud duplicada con la misma `Idempotency-Key` sigue en curso. El cuerpo incluye el pago con su estado actual.
- `POST /v1/payments/{id}/authorize` con riesgo `REVIEW`: el pago queda en `CREATED` con una revision abierta; un operador debe resolverla con `POST /v1/payments/{id}/risk-review`.
- `POST /v1/payments/{id}/refunds`: el reembolso queda en `PENDING`, `PROCESSING` o `UNKNOWN` y su importe sigue reservado.
- `POST /v1/reconciliation/runs` y `POST /v1/webhooks/deliveries/{id}/replay`: trabajos asincronos aceptados; consulta el recurso para ver su avance.

Un `202` no es un exito definitivo ni un fallo. Consulta el recurso hasta obtener un estado definitivo.

## Que significa UNKNOWN

Un pago o intento pasa a `UNKNOWN` cuando el proveedor **pudo haber procesado** la operacion pero Nexo no recibio una confirmacion fiable (por ejemplo, se perdio la respuesta o vencio el tiempo de espera). No asumas que fallo: el cobro o reembolso puede existir en el proveedor.

Mientras un pago esta en `UNKNOWN`:

- La API bloquea capturas, cancelaciones y nuevas autorizaciones con `409 STATE_CONFLICT` para evitar un segundo cobro.
- Las consultas (`GET /v1/payments/{id}` y `GET /v1/payments/{id}/attempts`) funcionan con normalidad.
- El worker de recuperacion consulta el estado en el mismo proveedor con la misma clave de idempotencia y actualiza el pago cuando obtiene evidencia.
- La conciliacion tambien puede resolver el pago con evidencia del estado de cuenta del proveedor (`payment-reconciliation`).

No marques un pago `UNKNOWN` como fallido manualmente ni reintentes la operacion con otra clave. Si necesitas reenviar la autorizacion original, usa la **misma `Idempotency-Key`** y el mismo payload: mientras siga en curso recibiras `202` con el mismo recurso, y cuando termine recibiras la respuesta original sin crear un segundo intento.

## Como consultar hasta estado definitivo

Para un pago, consulta `GET /v1/payments/{id}` (en el SDK, `client.payments.get(id)`) con espera creciente hasta que el estado sea definitivo: `AUTHORIZED`, `CAPTURED`, `FAILED`, `CANCELED`, `PARTIALLY_REFUNDED` o `REFUNDED`. Si el estado es `CREATED` con `risk.decision === "REVIEW"`, requiere revision manual; si es `PROCESSING` o `UNKNOWN`, sigue consultando o espera la recuperacion.

```ts
import { NexoClient } from "@nexo/sandbox-sdk";

const client = new NexoClient({
  baseUrl: "http://localhost:8080",
  accessToken: process.env.NEXO_ACCESS_TOKEN,
});

const terminal = new Set(["AUTHORIZED", "CAPTURED", "FAILED", "CANCELED", "PARTIALLY_REFUNDED", "REFUNDED"]);

async function waitForPayment(paymentId: string, attempts = 20): Promise<string> {
  let delayMs = 250;
  for (let i = 0; i < attempts; i += 1) {
    const payment = await client.payments.get(paymentId);
    if (terminal.has(payment.status)) {
      return payment.status;
    }
    await new Promise((resolve) => setTimeout(resolve, delayMs));
    delayMs = Math.min(delayMs * 2, 5000);
  }
  throw new Error(`payment ${paymentId} did not reach a terminal state`);
}
```

Para reembolsos, consulta `GET /v1/refunds/{id}` hasta que el estado sea `SUCCEEDED` o `FAILED`; `UNKNOWN` conserva la reserva. Para un run de conciliacion, usa `client.reconciliation.getRun(id)` hasta `COMPLETED` o `FAILED`.

Si un pago `UNKNOWN` no avanza, revisa el runbook operativo `docs/runbooks/unknown-payments.md` y las metricas `nexo_unknown_payments_total`. En el SDK, los conflictos de estado se manifiestan como `ConflictError` con `problem.code === "STATE_CONFLICT"`; no los reintentes automaticamente.
