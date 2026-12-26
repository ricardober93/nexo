# Webhooks y verificacion de firma

Los webhooks notifican eventos confirmados de pago a un endpoint del comercio. Cada entrega es un `POST` JSON firmado con HMAC-SHA256 usando el secreto del endpoint, que se muestra una sola vez al registrarlo con `POST /v1/webhooks/endpoints`.

## Cabeceras de la entrega

| Cabecera | Contenido |
| --- | --- |
| `Nexo-Event-Id` | Identificador estable del evento; se conserva en reintentos y replay. |
| `Nexo-Event-Type` | Tipo de evento, por ejemplo `payment.captured.v1`. |
| `Nexo-Timestamp` | Marca de tiempo Unix en segundos. |
| `Nexo-Signature` | `t=<timestamp>,v1=<hmac-sha256-hex>`. |
| `Content-Type` | `application/json`. |

Tipos de evento soportados: `payment.authorized.v1`, `payment.captured.v1`, `payment.failed.v1`, `payment.canceled.v1`, `payment.partially_refunded.v1` y `payment.refunded.v1`.

## Algoritmo de firma

1. Toma el cuerpo **exacto** recibido, como bytes/string, antes de parsearlo o reserializarlo.
2. Construye el mensaje `"<timestamp>.<cuerpo>"`, donde `timestamp` es el valor de `Nexo-Timestamp` (o el `t` de `Nexo-Signature`, que debe coincidir).
3. Calcula `HMAC-SHA256(secreto_del_endpoint, mensaje)` y codificalo en hexadecimal minuscula.
4. Compara en tiempo constante con el valor `v1` de `Nexo-Signature`.
5. Rechaza la entrega si el timestamp esta fuera de la tolerancia (por defecto 300 segundos) o si la firma no coincide.

Las entregas se reintentan con backoff hasta agotar los intentos y quedan como `DEAD` si nunca reciben 2xx. Un operador autorizado puede solicitar replay conservando el `Nexo-Event-Id` original. Los endpoints deben ser HTTPS publicos; para pruebas locales se puede habilitar `NEXO_WEBHOOK_ALLOW_PRIVATE=true` en la API.

## Ejemplo de verificacion con el SDK

```ts
import { verifyWebhookSignature } from "@nexo/sandbox-sdk";

const secret = process.env.NEXO_WEBHOOK_SECRET ?? "";

function handleWebhook(headers: Record<string, string | string[] | undefined>, rawBody: string): number {
  const timestamp = String(headers["nexo-timestamp"] ?? "");
  const signature = String(headers["nexo-signature"] ?? "");
  if (!verifyWebhookSignature({ secret, timestamp, signature, body: rawBody, toleranceSeconds: 300 })) {
    return 401;
  }
  const event = JSON.parse(rawBody) as { id: string; type: string };
  console.log("evento verificado", event.id, event.type);
  return 200;
}
```

`verifyWebhookSignature` acepta `signature` en formato `t=<timestamp>,v1=<hex>` (o solo el hex `v1`), comprueba que el `t` de la firma coincida con `timestamp`, valida la tolerancia con `now` en segundos Unix (por defecto la hora actual) y compara la firma en tiempo constante.

## Vector de prueba

El siguiente vector se usa tambien en `sdk/typescript/test/webhooks.test.ts` para mantener la guia sincronizada con el SDK:

```ts
const secret = "whsec_sandbox_ejemplo";
const timestamp = "1700000000";
const body = '{"id":"evt_01","type":"payment.captured.v1"}';
const signature = "t=1700000000,v1=fe7695f5bf3bc0b32cb05a640b588e0925f99693a4be83bce43d4511323a8737";
const valid = verifyWebhookSignature({
  secret,
  timestamp,
  signature,
  body,
  now: 1700000010,
});
// valid === true; cambiar un byte del body o usar un timestamp antiguo devuelve false.
```
