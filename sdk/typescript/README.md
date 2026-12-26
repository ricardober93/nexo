# @nexo/sandbox-sdk

SDK de TypeScript para el sandbox de Nexo (pagos simulados, sin dinero real ni datos de tarjeta). Los tipos se generan desde `contracts/openapi/nexo.yaml` y el cliente se mantiene a mano.

```bash
npm ci --prefix sdk/typescript
npm run build --prefix sdk/typescript
npm test --prefix sdk/typescript
```

```ts
import { NexoClient } from "@nexo/sandbox-sdk";

const client = new NexoClient({
  baseUrl: "http://localhost:8080",
  accessToken: process.env.NEXO_ACCESS_TOKEN,
});

const payment = await client.payments.create({
  merchant_id: "mer_dev",
  amount: { minor_units: 2500, currency: "EUR" },
  reference: "order-123",
});
const authorized = await client.payments.authorize(payment.id);
const captured = await client.payments.capture(authorized.id);
console.log(captured.status);
```

El SDK genera una `Idempotency-Key` por operacion logica, la reutiliza en reintentos de red o `5xx` y lanza errores tipados RFC 9457.

- [Guia del sandbox](../../docs/guides/sandbox.md)
- [Idempotencia](../../docs/guides/idempotency.md)
- [Errores](../../docs/guides/errors.md)
- [Pagos UNKNOWN y 202](../../docs/guides/unknown-payments.md)
- [Webhooks](../../docs/guides/webhooks.md)
- [Changelog](CHANGELOG.md)
