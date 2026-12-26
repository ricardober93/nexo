---
name: "merchant-dashboard"
description: "Dashboard React para operar pagos, ledger y conciliacion"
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
last_implementation_at: "2026-12-26T20:30:04Z"
---

# Dashboard de operaciones

## Goal

Entregar un dashboard React y TypeScript para que operadores investiguen pagos, intentos, timeline, ledger, conciliacion y salud de proveedores, con RBAC, distincion clara de datos simulados y estados pendientes, consumiendo solo la API `/v1`.

## Decisions

- Arquitectura hexagonal: el dashboard es un adaptador de entrada que consume la API HTTP versionada desde `web/` con un cliente tipado generado desde OpenAPI y no comparte codigo interno de Go.
- React, TypeScript y Vite en `web/`, con TanStack Query para estado de servidor y Tailwind para estilos; se descartan SSR o un framework full-stack para mantener la API Go como unica fuente de datos.
- Autenticacion con OIDC/JWT contra el emisor configurado y token Bearer en cada llamada; se descartan sesiones gestionadas por el backend.
- Las acciones disponibles dependen del rol (resolver discrepancias, revisar riesgo, replay de webhooks) y el servidor siempre vuelve a autorizar; se descarta confiar solo en ocultar botones.
- Un banner permanente indica que el entorno es sandbox y los estados pendientes o inciertos usan un componente visual distinto de los definitivos; se descartan mensajes ambiguos.
- Out of scope: onboarding de comercios, graficas avanzadas de negocio, modo offline, aplicacion movil e internacionalizacion completa.

## Phases

### Phase 1: Listado, detalle de pago y timeline

Entrega la navegacion base del dashboard, el listado de pagos con filtros y paginacion, el detalle con intentos, timeline, ledger y webhooks, y el endpoint de timeline en la API.

**Contracts**

```go
// Endpoints que consume el dashboard
// GET /v1/payments?status=&merchant_id=&created_from=&created_to=&cursor=&limit=
// GET /v1/payments/{id}
// GET /v1/payments/{id}/attempts
// GET /v1/payments/{id}/timeline -> 200 {transitions, attempts, provider_operations, ledger_entries, webhook_deliveries, routing_decision}

// web/src/api/types.ts (generado desde contracts/openapi/nexo.yaml)
type Payment = { id: string; merchantId: string; amount: Money; status: PaymentStatus; capturedAmount: Money; refundedAmount: Money; reference: string; version: number; createdAt: string; updatedAt: string }
type Timeline = { transitions: StatusTransition[]; attempts: Attempt[]; providerOperations: ProviderOperation[]; ledgerEntries: LedgerEntryRef[]; webhookDeliveries: DeliveryRef[]; routingDecision?: RoutingDecision }
type PaymentFilters = { status?: PaymentStatus; merchantId?: string; createdFrom?: string; createdTo?: string }

// web/src/features/payments/
// PaymentsPage: tabla con filtros y paginacion por cursor
// PaymentDetailPage: resumen, timeline, intentos, ledger y webhooks
// Componentes: SandboxBanner, PendingStatusBadge, EmptyState, ErrorState
```

**Tests**

- `web/src/features/payments/payments.test.tsx` (Testing Library): los filtros envian los parametros correctos; estado vacio con accion para limpiar filtros; error con reintento; `PendingStatusBadge` distingue PROCESSING y UNKNOWN de estados definitivos.
- `web/e2e/payment-investigation.spec.ts` (Playwright): un viewer inicia sesion, filtra UNKNOWN, abre el pago y ve timeline e intentos sin acciones de captura, reembolso ni resolucion.

- [x] Implementar `GET /v1/payments` con filtros y paginacion y `GET /v1/payments/{id}/timeline` en la API, y actualizar `contracts/openapi/nexo.yaml`.
- [x] Crear `web/` con Vite, TypeScript, Tailwind, TanStack Query y el cliente API generado desde OpenAPI.
- [x] Implementar el layout con navegacion, login OIDC, `SandboxBanner` y manejo de sesion y errores.
- [x] Implementar `PaymentsPage` con filtros, paginacion por cursor, `EmptyState` y `ErrorState`.
- [x] Implementar `PaymentDetailPage` con resumen, timeline, intentos, ledger y webhooks y `PendingStatusBadge`.
- [x] Escribir las pruebas de componentes y el e2e de investigacion de un pago UNKNOWN.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Ledger, conciliacion, proveedores y acciones por rol

Entrega las vistas de ledger, runs y discrepancias de conciliacion, salud de proveedores, entregas de webhooks y revisiones de riesgo, con acciones visibles y autorizadas segun el rol.

**Contracts**

```go
// Endpoints que consume el dashboard
// GET  /v1/ledger/entries?payment_id=&account_id=&cursor=&limit=
// GET  /v1/reconciliation/runs/{id}
// GET  /v1/reconciliation/discrepancies?status=&provider_id=&type=&cursor=&limit=
// POST /v1/reconciliation/discrepancies/{id}/resolve {resolution, reason}
// GET  /v1/providers/health -> 200 [{provider_id, healthy, breaker_state, success_rate, latency_p95_ms}]
// GET  /v1/webhooks/deliveries?status=&endpoint_id=&cursor=&limit=
// POST /v1/webhooks/deliveries/{id}/replay
// GET  /v1/risk/policies
// POST /v1/payments/{id}/risk-review {decision, reason}

// web/src/features/{ledger,reconciliation,providers,webhooks,risk}/
// PermissionGate: oculta acciones no permitidas segun los roles del token; el servidor sigue autorizando
```

**Tests**

- `web/src/features/actions.test.tsx`: un viewer no ve acciones de resolucion, replay ni revision de riesgo; un operator si las ve y recibe confirmacion de exito o error.
- `web/e2e/reconciliation-actions.spec.ts` (Playwright): un operator resuelve una discrepancia con motivo y ve la auditoria; la vista de proveedores muestra un circuit breaker abierto con su motivo; el ledger muestra postings balanceados. Se ejecuta despues del e2e de investigacion porque el breaker abierto excluye al proveedor durante la vida del proceso de API.

- [x] Exponer `GET /v1/providers/health` en la API y el cliente tipado correspondiente.
- [x] Implementar las vistas de ledger, conciliacion, proveedores, webhooks y riesgo con sus estados de carga, vacio y error.
- [x] Implementar `PermissionGate` y los formularios de resolucion de discrepancia, revision de riesgo y replay con motivo obligatorio.
- [x] Conectar las acciones con los endpoints existentes y mostrar la confirmacion y el registro de auditoria.
- [x] Escribir las pruebas de visibilidad por rol y los e2e de acciones de operator.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Fase 2 completada y verificada. Pendiente autorrevision final, archivo del cambio y sincronizacion de `openspec/specs/merchant-dashboard/spec.md`.

Investigar un pago UNKNOWN sin tocarlo: claridad total y botones solo para quien puede. 🐢 💨
