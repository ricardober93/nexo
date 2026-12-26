---
name: "payment-reconciliation"
description: "Conciliacion con registros externos y resolucion de UNKNOWN"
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
last_implementation_at: "2026-12-26T00:33:04Z"
---

# Conciliacion de pagos

## Goal

Comparar los registros internos con el estado de cuenta de los proveedores, clasificar y persistir las diferencias, resolver automaticamente los pagos UNKNOWN con evidencia y permitir resoluciones manuales auditadas. Al terminar, ninguna operacion incierta queda sin una decision trazable.

## Decisions

- Arquitectura hexagonal: dominio de comparacion puro, `ReconciliationService` como puerto de entrada, y `StatementClient`, `PaymentResolver` y `AuditRecorder` como puertos de salida implementados por adaptadores.
- El run obtiene el estado de cuenta con `providers.StatementClient` y lo persiste como snapshot en `reconciliation_external_operations`; se descarta comparar contra respuestas en vivo no guardadas.
- El emparejamiento usa proveedor y referencia externa y, si falta, la clave de idempotencia; se descarta emparejar por importe y fecha.
- Clasificaciones: `MISSING_INTERNAL`, `MISSING_EXTERNAL`, `AMOUNT_MISMATCH`, `CURRENCY_MISMATCH` y `STATUS_MISMATCH`; una discrepancia abierta es unica por tenant, proveedor, operacion externa y tipo.
- La resolucion automatica se delega en los contratos de aplicacion de pagos, reembolsos y ledger dentro de la misma transaccion; reconciliacion no escribe tablas de otros modulos.
- El run es asincrono: la API responde 202 y el worker lo ejecuta; se descarta bloquear la peticion HTTP.
- La resolucion manual exige permiso, motivo y auditoria; se descarta cualquier correccion silenciosa.
- Out of scope: extractos bancarios reales, importacion de CSV de terceros, ajustes contables manuales y conciliacion de tarjetas.

## Phases

### Phase 1: Run de conciliacion y clasificacion de discrepancias

Entrega la ejecucion asincrona de conciliaciones por proveedor y periodo, el snapshot del estado de cuenta, la clasificacion de diferencias y la consulta de runs y discrepancias.

**Contracts**

```go
// Dominio: internal/reconciliation/domain
type RunStatus string // PENDING, RUNNING, COMPLETED, FAILED
type DiscrepancyType string // MISSING_INTERNAL, MISSING_EXTERNAL, AMOUNT_MISMATCH, CURRENCY_MISMATCH, STATUS_MISMATCH
type DiscrepancyStatus string // OPEN, RESOLVED_AUTO, RESOLVED_MANUAL
type Run struct {
    ID, TenantID, ProviderID string; PeriodStart, PeriodEnd time.Time
    Status RunStatus; Checked, Matched, DiscrepancyCount int
    Error string; StartedAt, FinishedAt *time.Time
}
type InternalOperation struct { PaymentID, ProviderID, ProviderReference, IdempotencyKey, Operation, Status, Currency string; AmountMinor int64 }
type ExternalOperation struct { ProviderID, ProviderReference, IdempotencyKey, Operation, Status, Currency string; AmountMinor int64; OccurredAt time.Time }
type Discrepancy struct {
    ID, TenantID, RunID, ProviderID, PaymentID, ExternalRef, InternalRef string
    Type DiscrepancyType; Status DiscrepancyStatus
    Resolution, ResolvedBy, Reason string; CreatedAt time.Time; ResolvedAt *time.Time
}
func Compare(providerID string, internal []InternalOperation, external []ExternalOperation) []Discrepancy

// Aplicacion: internal/reconciliation/application
type ReconciliationService struct { /* ... */ }
func (s *ReconciliationService) StartRun(ctx context.Context, cmd StartRunCommand) (Run, error)
func (s *ReconciliationService) GetRun(ctx context.Context, tenantID, runID string) (Run, error)
func (s *ReconciliationService) ListDiscrepancies(ctx context.Context, q ListDiscrepanciesQuery) (Page[Discrepancy], error)
func (s *ReconciliationService) ExecuteRun(ctx context.Context, tenantID, runID string) error
type StartRunCommand struct { TenantID, ProviderID string; PeriodStart, PeriodEnd time.Time }

// API HTTP
// POST /v1/reconciliation/runs {provider_id, period_start, period_end} -> 202 Run
// GET  /v1/reconciliation/runs/{id} -> 200 Run
// GET  /v1/reconciliation/discrepancies?run_id=&provider_id=&type=&status=&cursor=&limit= -> 200 pagina
// Problem: {type, title, status, detail, instance, code}

// Esquema SQL
// reconciliation_runs(id, tenant_id, provider_id, period_start, period_end, status, checked, matched, discrepancy_count, error, started_at, finished_at)
// reconciliation_external_operations(run_id, provider_id, provider_reference, idempotency_key, operation, status, amount_minor, currency, occurred_at)
// reconciliation_discrepancies(id, tenant_id, run_id, provider_id, payment_id, external_ref, internal_ref, type, status, resolution, resolved_by, reason, created_at, resolved_at)
// Indice unico parcial en discrepancias abiertas por (tenant_id, provider_id, external_ref, type) WHERE status = 'OPEN'
```

**Tests**

- `internal/reconciliation/domain/compare_test.go`: coincidencias, faltante en interno, faltante en externo, importe distinto, moneda distinta, estado distinto y emparejamiento por clave de idempotencia.
- `tests/integration/reconciliation_run_test.go` (PostgreSQL + simulador): un run contra el estado de cuenta del simulador clasifica las diferencias y termina COMPLETED con contadores; un run repetido no duplica discrepancias abiertas; un fallo al obtener el estado de cuenta deja el run FAILED con motivo; la consulta respeta filtros y tenant.

- [x] Crear las migraciones de runs, snapshot externo y discrepancias con el indice unico parcial de abiertas.
- [x] Implementar el dominio de comparacion y clasificacion con sus pruebas de tabla.
- [x] Implementar `StartRun`, `GetRun`, `ListDiscrepancies` y `ExecuteRun` con repositorios sqlc siguiendo el patron de `internal/payments/adapters/postgres`.
- [x] Conectar `ExecuteRun` al worker con toma de runs PENDING y apagado ordenado.
- [x] Exponer los endpoints de runs y discrepancias con errores RFC 9457 y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de conciliacion contra el simulador con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Resolucion automatica de UNKNOWN y manual auditada

Entrega la resolucion automatica de pagos y reembolsos inciertos usando la evidencia del estado de cuenta, la resolucion manual con permisos y auditoria, y la referencia de evidencia en cada discrepancia.

**Contracts**

```go
// Puertos que consume reconciliation: internal/reconciliation/application
type PaymentResolver interface {
    ResolveFromEvidence(ctx context.Context, cmd ResolvePaymentCommand) error
}
type ResolvePaymentCommand struct { TenantID, PaymentID, ProviderReference, Operation, Outcome string }
// Outcome: AUTHORIZED, CAPTURED, FAILED, REFUND_SETTLED, REFUND_FAILED
type AuditRecorder interface {
    Record(ctx context.Context, tenantID, actor, action, resourceType, resourceID, reason string) error
}

// Aplicacion
func (s *ReconciliationService) ResolveDiscrepancy(ctx context.Context, cmd ResolveDiscrepancyCommand) (Discrepancy, error)
type ResolveDiscrepancyCommand struct { TenantID, DiscrepancyID, Actor, Resolution, Reason string }

// API HTTP
// POST /v1/reconciliation/discrepancies/{id}/resolve {resolution, reason} -> 200 Discrepancy (roles operator, admin)
// Discrepancy incluye evidence: {external_ref, internal_ref, resolved_by, reason, resolved_at}
```

**Tests**

- `tests/integration/reconciliation_resolution_test.go`: pago UNKNOWN con evidencia externa de autorizacion pasa a AUTHORIZED y completa el intento; con evidencia de captura pasa a CAPTURED con un solo asiento; con evidencia de rechazo o ausencia pasa a FAILED; procesar dos veces la misma evidencia no duplica estado ni asientos; un operador autorizado resuelve manualmente con motivo y auditoria; un viewer recibe 403.

- [ ] Implementar `ResolveFromEvidence` en pagos y reembolsos reutilizando las transiciones y referencias unicas existentes.
- [ ] Implementar la resolucion automatica de discrepancias en `ExecuteRun` con referencia a la evidencia externa e interna.
- [ ] Implementar `ResolveDiscrepancy` con comprobacion de rol, motivo obligatorio y registro de auditoria.
- [ ] Exponer `POST /v1/reconciliation/discrepancies/{id}/resolve` y actualizar `contracts/openapi/nexo.yaml`.
- [ ] Escribir las pruebas de integracion de resolucion automatica y manual con Testcontainers.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Run `/openspec-apply-change` to implement the next phase: Phase 2 (Resolucion automatica de UNKNOWN y manual auditada).

La evidencia manda: lo incierto se aclara una sola vez y queda escrito. 🐢 💨
