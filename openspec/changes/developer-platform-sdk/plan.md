---
name: "developer-platform-sdk"
description: "OpenAPI, SDK TypeScript y documentacion para desarrolladores"
created_at: "2026-12-25T16:36:13Z"

created_by:
  tool: "OpenCode"
  model:
    name: "DeepSeek V4.1 Flash"
    version: "1214"
    reasoning_effort: "high"
implemented_by:
  tool: "OpenCode"
  model:
    name: "DeepSeek V4.1 Flash"
    version: "1214"
    reasoning_effort: "high"
last_implementation_at: "2026-12-26T16:58:33Z"
---

# Plataforma para desarrolladores

## Goal

Publicar la API en OpenAPI, un SDK de TypeScript tipado con idempotencia y errores tipados, un ejemplo ejecutable de extremo a extremo y documentacion de sandbox, errores y webhooks. Al terminar, un desarrollador externo integra pagos sin usar el dashboard.

## Decisions

- Arquitectura hexagonal: el contrato OpenAPI es la frontera entre la API y sus consumidores; el SDK en `sdk/typescript` es un adaptador cliente independiente que no importa tipos internos de Go.
- OpenAPI 3.1 como fuente de verdad del contrato HTTP en `contracts/openapi/nexo.yaml`; los tipos del SDK se generan con `openapi-typescript` y el cliente se mantiene a mano; se descarta escribir el SDK sin generacion de tipos.
- El SDK genera una Idempotency-Key unica por operacion logica y la reutiliza en reintentos automaticos solo de errores de red o 5xx; se descarta reintentar 409 o 422.
- Los errores son tipados como jerarquia `NexoError` con subtipos por codigo de problema RFC 9457; se descartan errores genericos con texto libre.
- El SDK se publica como paquete npm del monorepo y se versiona con changelog; se descarta publicarlo en un registro publico en esta fase.
- Out of scope: SDK en otros lenguajes, generacion de SDK con openapi-generator, webhooks entrantes y CLI de administracion.

## Phases

### Phase 1: Contrato OpenAPI y SDK tipado con ejemplo ejecutable

Entrega el contrato OpenAPI completo y validado, el SDK con metodos tipados, idempotencia automatica y errores tipados, y un ejemplo que crea, autoriza, consulta y captura un pago contra el sandbox.

**Contracts**

```ts
// sdk/typescript/src/client.ts
export interface NexoClientOptions {
  baseUrl: string; apiKey?: string; accessToken?: string
  fetch?: typeof fetch; idempotencyKeyFactory?: () => string
}
export class NexoClient {
  payments: {
    create(input: CreatePaymentInput, opts?: RequestOptions): Promise<Payment>
    get(id: string, opts?: RequestOptions): Promise<Payment>
    authorize(id: string, opts?: RequestOptions): Promise<Payment>
    capture(id: string, opts?: RequestOptions): Promise<Payment>
    cancel(id: string, opts?: RequestOptions): Promise<Payment>
    refund(id: string, input: RefundInput, opts?: RequestOptions): Promise<Refund>
    listAttempts(id: string, opts?: RequestOptions): Promise<Page<PaymentAttempt>>
  }
  ledger: { listEntries(query?: LedgerQuery): Promise<Page<JournalEntry>> }
  reconciliation: {
    startRun(input: StartRunInput): Promise<ReconciliationRun>
    getRun(id: string): Promise<ReconciliationRun>
    listDiscrepancies(query?: DiscrepancyQuery): Promise<Page<Discrepancy>>
  }
}
export class NexoError extends Error { readonly problem: Problem; readonly status: number }
export class IdempotencyConflictError extends NexoError {}
export class ValidationError extends NexoError {}
export class RateLimitError extends NexoError { readonly retryAfterSeconds: number }

// contracts/openapi/nexo.yaml: todas las rutas /v1, esquemas, Problem, cabeceras de idempotencia y respuestas 202
// examples/typescript/capture-payment.ts: crea, autoriza, consulta y captura un pago contra el sandbox
```

**Tests**

- `tests/contract/openapi_test.go`: todas las rutas de la API estan documentadas, los esquemas validan y las respuestas de integracion cumplen el contrato; una ruta sin documentar o un esquema incompatible hacen fallar la prueba.
- `sdk/typescript/test/client.test.ts` (contra la API sandbox en Testcontainers): crea un pago sin clave explicita y comprueba que se genera y reutiliza en un reintento de red; 409 y 422 lanzan errores tipados; 429 expone el tiempo de reintento; el ejemplo `capture-payment.ts` termina con exito.

- [x] Completar `contracts/openapi/nexo.yaml` con todas las rutas, esquemas, errores RFC 9457 y cabeceras, y anadir su validacion con linter en CI.
- [x] Configurar `sdk/typescript` con generacion de tipos desde OpenAPI y el cliente con `NexoClient`, opciones de autenticacion y factoria de claves de idempotencia.
- [x] Implementar los metodos de pagos, ledger y conciliacion con reintentos seguros, claves de idempotencia reutilizadas y errores tipados.
- [x] Escribir el ejemplo `examples/typescript/capture-payment.ts` y el script para ejecutarlo contra Compose.
- [x] Anadir las pruebas de contrato OpenAPI y las pruebas del SDK contra la API sandbox.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Documentacion de sandbox, webhooks, errores y CI del SDK

Entrega las guias de sandbox, idempotencia, errores, pagos UNKNOWN y webhooks con verificacion de firma, el changelog del SDK y el job de CI que lo prueba contra la API.

**Contracts**

```ts
// sdk/typescript/src/webhooks.ts
export function verifyWebhookSignature(input: {
  secret: string; timestamp: string; signature: string; body: string
  toleranceSeconds?: number; now?: number
}): boolean

// docs/guides/sandbox.md: credenciales, entorno, datos simulados
// docs/guides/idempotency.md: cuando generar la clave, reintentos y 409
// docs/guides/errors.md: catalogo de problemas RFC 9457 y accion recomendada
// docs/guides/unknown-payments.md: que significa 202 y UNKNOWN, y como consultar hasta estado definitivo
// docs/guides/webhooks.md: cabeceras, firma y ejemplo de verificacion
// sdk/typescript/CHANGELOG.md y sdk/typescript/package.json con version independiente
```

**Tests**

- `sdk/typescript/test/webhooks.test.ts`: la verificacion de firma acepta una entrega valida y rechaza cuerpo alterado o timestamp antiguo; el ejemplo de la guia de webhooks coincide con el test.
- `.github/workflows/sdk.yml`: ejecuta las pruebas del SDK contra la API sandbox y valida OpenAPI; un cambio incompatible de la API hace fallar el job.

- [ ] Implementar `verifyWebhookSignature` y las guias de sandbox, idempotencia, errores, pagos UNKNOWN y webhooks.
- [ ] Escribir el changelog y el versionado independiente del SDK.
- [ ] Anadir el workflow de CI que valida OpenAPI y ejecuta las pruebas del SDK contra la API sandbox.
- [ ] Escribir las pruebas de verificacion de firma y de coherencia de ejemplos de la documentacion.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Implementar la Fase 2: guias de sandbox, idempotencia, errores, pagos UNKNOWN y webhooks con verificacion de firma, changelog y CI del SDK.

Una clave, un pago, un ejemplo que corre: integrar Nexo sin abrir el dashboard. 🐢 💨
