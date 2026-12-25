---
name: "payment-idempotency"
description: "Claves de idempotencia persistentes y recuperacion de operaciones en curso"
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
last_implementation_at: "2026-12-25T18:12:34Z"
---

# Idempotencia de operaciones financieras

## Goal

Hacer que cada mutacion financiera sea segura de reintentar: una sola operacion logica por clave y payload, el mismo resultado en cada replay, 409 cuando el payload cambia y recuperacion tras caidas sin provocar un segundo cobro.

## Decisions

- Arquitectura hexagonal: la idempotencia entra por el puerto `IdempotencyStore` en `internal/payments/application` y se implementa con un adaptador PostgreSQL en `adapters/postgres`; ni los handlers ni el dominio conocen la tabla.
- Persistir las claves en PostgreSQL con unicidad por tenant, operacion y clave; se descartan locks en Redis o memoria porque la integridad no puede depender de ellos.
- Hash canonico SHA-256 del payload normalizado (claves ordenadas, importes en unidades menores); se descarta comparar JSON en bruto.
- Reserva en una transaccion corta, llamada externa fuera de la transaccion y resultado en otra transaccion corta; la clave transita de IN_PROGRESS a COMPLETED.
- Un duplicado legitimo mientras la operacion esta en curso espera el resultado hasta el deadline y, si no termina, recibe 202 con el recurso; se descarta responder 409 a un duplicado con el mismo payload.
- La clave de idempotencia enviada al proveedor deriva de la operacion logica, de modo que recuperacion y reintentos reutilizan exactamente la misma.
- Se guarda un snapshot de la respuesta (status, content-type y cuerpo) para reproducir el replay byte a byte; se descarta reconstruirla desde el estado actual.
- Out of scope: cache de idempotencia en Redis, TTL configurable por tenant y purga automatica de claves historicas.

## Phases

### Phase 1: Idempotencia en creacion y autorizacion

Entrega la reserva, el replay y el conflicto de payload en `POST /v1/payments` y `POST /v1/payments/{id}/authorize`, resistente a concurrencia real y a reinicios de la API.

**Contracts**

```go
// API HTTP
// Idempotency-Key obligatorio en POST /v1/payments y POST /v1/payments/{id}/authorize
// 400 VALIDATION_ERROR si falta la clave
// 409 IDEMPOTENCY_KEY_REUSED si el payload canonico difiere
// Replay: mismo status, Content-Type y cuerpo que la primera respuesta

// Aplicacion: internal/payments/application
type IdempotencyState string // IN_PROGRESS, COMPLETED
type IdempotencyRecord struct {
    TenantID string; Operation string; Key string
    RequestHash [32]byte; State IdempotencyState
    ResponseStatus int; ResponseContentType string; ResponseBody []byte
    ResourceID string; CreatedAt time.Time; CompletedAt *time.Time; ExpiresAt time.Time
}
type IdempotencyStore interface {
    Reserve(ctx context.Context, rec IdempotencyRecord) (existing IdempotencyRecord, created bool, err error)
    Complete(ctx context.Context, tenantID, operation, key string, resp StoredResponse) error
    Get(ctx context.Context, tenantID, operation, key string) (IdempotencyRecord, error)
    WaitForCompletion(ctx context.Context, tenantID, operation, key string, until time.Time) (IdempotencyRecord, error)
}
type StoredResponse struct { Status int; ContentType string; Body []byte }
func CanonicalPayloadHash(v any) ([32]byte, error)

// Aplicacion: decorador o servicio
func (s *PaymentService) CreatePayment(ctx context.Context, cmd CreatePaymentCommand) (PaymentIntent, error) // ahora recibe IdempotencyKey en el comando
func (s *PaymentService) AuthorizePayment(ctx context.Context, cmd AuthorizePaymentCommand) (PaymentIntent, error)

// Esquema SQL
// payments_idempotency_keys(tenant_id, operation, idempotency_key, request_hash bytea NOT NULL, state text NOT NULL,
//   response_status int, response_content_type text, response_body bytea, resource_id text,
//   created_at timestamptz, completed_at timestamptz, expires_at timestamptz,
//   PRIMARY KEY (tenant_id, operation, idempotency_key))
```

**Tests**

- `internal/payments/application/idempotency_test.go`: mismo payload devuelve la respuesta guardada sin ejecutar de nuevo; payload distinto devuelve conflicto; operacion en curso devuelve el resultado al completarse; falta de clave devuelve error de validacion.
- `tests/integration/idempotency_concurrency_test.go` (PostgreSQL real + API HTTP): 100 solicitudes concurrentes con la misma clave y payload crean un solo pago y un solo intento, y todas reciben la misma respuesta; el mismo escenario con payload distinto devuelve 409; claves iguales en tenants distintos no interfieren; la respuesta persiste tras reiniciar la API.

- [x] Crear la migracion `payments_idempotency_keys` con la clave primaria compuesta y el indice para localizar claves en curso.
- [x] Implementar `CanonicalPayloadHash` y `IdempotencyStore` sqlc siguiendo el patron de repositorios de `internal/payments/adapters/postgres`.
- [x] Integrar la reserva y el replay en `CreatePayment` y `AuthorizePayment` dentro de la misma transaccion corta que crea el intento, sin envolver la llamada al proveedor.
- [x] Agregar el encabezado obligatorio, el 409 de conflicto y el snapshot de respuesta en los handlers de `internal/payments/adapters/http`.
- [x] Hacer que una solicitud duplicada en curso espere el resultado o devuelva 202 con el recurso, y documentar el comportamiento en `contracts/openapi/nexo.yaml`.
- [x] Escribir la prueba de integracion de 100 solicitudes concurrentes y el caso de payload distinto contra PostgreSQL con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Recuperacion tras reinicio y operaciones pendientes

Entrega el registro de operaciones de proveedor con clave estable, el worker que recupera claves atascadas tras un reinicio y la garantia de que una caida despues de la respuesta externa no produce otro cobro.

**Contracts**

```go
// Aplicacion: internal/payments/application
type RecoveryService struct { /* ... */ }
func (s *RecoveryService) RecoverPending(ctx context.Context, limit int) (RecoveryReport, error)
type RecoveryReport struct { Scanned int; Completed int; Retried int; StillUnknown int }

// Puerto de proveedor: internal/providers
type Gateway interface {
    GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error)
}
type StatusRequest struct { ProviderID, IdempotencyKey string }

// Esquema SQL
// payments_idempotency_keys: columnas nuevas owner_id text, lease_expires_at timestamptz, attempts int NOT NULL DEFAULT 0
// payments_provider_operations(id, tenant_id, payment_id, attempt_id, provider_id, type, idempotency_key, request_hash bytea,
//   state text, provider_reference text, error_class text, started_at, finished_at, UNIQUE (provider_id, idempotency_key))
```

**Tests**

- `tests/integration/idempotency_recovery_test.go`: el stub de proveedor registra la autorizacion y simula la caida antes de persistir; tras arrancar de nuevo, el worker consulta `GetStatus` con la misma clave, completa el pago y existe una sola autorizacion externa; una operacion que nunca llego al proveedor se reintenta o se marca fallida de forma segura; `pg_stat_activity` confirma que no queda una transaccion abierta mientras el proveedor tarda.
- `internal/payments/application/recovery_test.go`: seleccion de claves con lease vencido, resolucion por evidencia y liberacion segura.

- [ ] Crear la migracion de `payments_provider_operations` con la unicidad por proveedor y clave, y anadir el lease a `payments_idempotency_keys`.
- [ ] Registrar cada llamada externa con su clave estable derivada del intento y reutilizarla en reintentos y consultas de estado.
- [ ] Implementar `RecoveryService.RecoverPending` y conectarlo a `cmd/worker` con ejecucion periodica y apagado ordenado.
- [ ] Agregar al stub de proveedor un gancho para simular la caida despues de procesar y antes de persistir el resultado.
- [ ] Exponer la metrica de claves en curso y recuperadas para que observabilidad la consuma en fases posteriores.
- [ ] Escribir las pruebas de integracion de caida despues de la respuesta externa y de operacion que nunca llego al proveedor.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Run `/openspec-apply-change` to implement the next phase: Phase 2 (Recuperacion tras reinicio y operaciones pendientes).

Reintentar sin miedo: la misma clave, el mismo pago, cero sustos. 🐢 💨
