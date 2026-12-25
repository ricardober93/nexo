---
name: "payment-domain-core"
description: "Nucleo de dominio de pagos: dinero, estados, intentos e historial"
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
last_implementation_at: "2026-12-25T17:06:53Z"
---

# Nucleo de dominio de pagos

## Goal

Construir la base del proyecto y el ciclo de vida de un pago (crear, autorizar, capturar y cancelar) con reglas de dinero y estados aisladas de la infraestructura. Al terminar, un pago puede recorrerse de punta a punta por HTTP contra un proveedor de prueba, con persistencia en PostgreSQL e historial auditable.

## Decisions

- Go con net/http + Chi, PostgreSQL con pgx, sqlc y Goose, y React/TypeScript para el dashboard; alternativa descartada: ORM o framework pesado, porque la integridad financiera se beneficia de SQL explicito.
- Arquitectura hexagonal dentro de cada modulo: `domain` con reglas puras, `application` con casos de uso y puertos de entrada y salida, y `adapters/http` y `adapters/postgres` como adaptadores; `cmd/api` y `cmd/worker` son el composition root. Se descarta mezclar logica de negocio en handlers o repositorios.
- Monolito modular: cada modulo es dueno de sus tablas y no lee tablas de otro modulo; se comunica con otros modulos solo a traves de sus puertos de aplicacion. Se descarta extraer microservicios en esta fase.
- Dinero como int64 en unidades menores mas moneda ISO 4217; nunca float64. Sin conversion entre monedas.
- Identificadores opacos UUIDv7 generados en la aplicacion y marcas de tiempo en UTC.
- Captura unica por el importe autorizado completo en el MVP; se descarta la captura parcial.
- El historial de estados y los intentos se persisten en la misma transaccion que el cambio de estado; se descarta derivarlos solo de logs.
- El puerto de proveedor se define desde el inicio con un stub en memoria para pruebas y desarrollo local; los simuladores HTTP llegan en `provider-abstraction`.
- La fase 1 usa un principal de desarrollo por token configurado; OIDC, API keys y RBAC llegan en `multi-tenant-security`.
- Out of scope: idempotencia HTTP, routing, ledger, reembolsos, reconciliacion, Kafka, webhooks, dashboard, proveedores reales y captura parcial.

## Phases

### Phase 1: Fundacion y recorrido vertical de un pago

Entrega la estructura del repositorio, el entorno local, CI, el modulo de pagos con su dominio, aplicacion, persistencia y HTTP, el puerto de proveedor con stub, y los endpoints para crear, consultar y autorizar un pago.

**Contracts**

```go
// API HTTP
// POST /v1/payments -> 201 Payment
//   request:  {"merchant_id":"mer_...","amount":{"minor_units":100000,"currency":"EUR"},"reference":"order-123"}
// GET /v1/payments/{id} -> 200 Payment
// POST /v1/payments/{id}/authorize -> 200 Payment | 202 Payment
// GET /v1/payments/{id}/attempts?cursor=&limit= -> 200 {"data":[PaymentAttempt],"next_cursor":"..."}
//
// Payment: {id, merchant_id, amount, status, captured_amount, refunded_amount, reference, version, created_at, updated_at}
// Problem: {type, title, status, detail, instance, code} con Content-Type application/problem+json

// Dominio (sin dependencias de infraestructura): internal/payments/domain
type Currency string
type Money struct { MinorUnits int64; Currency Currency }
func NewMoney(minorUnits int64, currency string) (Money, error)
func (m Money) Add(other Money) (Money, error)
func (m Money) Sub(other Money) (Money, error)

type PaymentStatus string
const (
    PaymentCreated PaymentStatus = "CREATED"
    PaymentProcessing PaymentStatus = "PROCESSING"
    PaymentAuthorized PaymentStatus = "AUTHORIZED"
    PaymentCaptured PaymentStatus = "CAPTURED"
    PaymentFailed PaymentStatus = "FAILED"
    PaymentCanceled PaymentStatus = "CANCELED"
    PaymentUnknown PaymentStatus = "UNKNOWN"
    PaymentPartiallyRefunded PaymentStatus = "PARTIALLY_REFUNDED"
    PaymentRefunded PaymentStatus = "REFUNDED"
)

type AttemptOperation string // AUTHORIZE, CAPTURE, CANCEL
type AttemptStatus string    // PENDING, SUCCEEDED, FAILED, UNKNOWN
type FailureClass string     // DECLINED, REJECTED, UNAVAILABLE, UNKNOWN_OUTCOME

type PaymentIntent struct {
    ID string; TenantID string; MerchantID string
    Amount Money; Status PaymentStatus
    CapturedAmount Money; RefundedAmount Money
    Version int64; CreatedAt time.Time; UpdatedAt time.Time
}
func NewPaymentIntent(id, tenantID, merchantID, reference string, amount Money, now time.Time) (PaymentIntent, error)
func (p *PaymentIntent) BeginAuthorization(attemptID string, now time.Time) error
func (p *PaymentIntent) ApplyAuthorization(attemptID string, result AttemptResult, now time.Time) error
func (p *PaymentIntent) ApplyRefundSettled(amount Money, now time.Time) error

type PaymentAttempt struct {
    ID string; PaymentID string; TenantID string; ProviderID string
    Operation AttemptOperation; Status AttemptStatus
    ProviderReference string; FailureClass FailureClass
    CreatedAt time.Time; UpdatedAt time.Time
}
type AttemptResult struct { Status AttemptStatus; ProviderReference string; FailureClass FailureClass }

// Puertos de entrada y salida y casos de uso: internal/payments/application
type PaymentService struct { /* ... */ }
func (s *PaymentService) CreatePayment(ctx context.Context, cmd CreatePaymentCommand) (PaymentIntent, error)
func (s *PaymentService) AuthorizePayment(ctx context.Context, cmd AuthorizePaymentCommand) (PaymentIntent, error)
func (s *PaymentService) GetPayment(ctx context.Context, tenantID, paymentID string) (PaymentIntent, error)
func (s *PaymentService) ListAttempts(ctx context.Context, q ListAttemptsQuery) (Page[PaymentAttempt], error)

type CreatePaymentCommand struct { TenantID, MerchantID, Reference string; Amount Money }
type AuthorizePaymentCommand struct { TenantID, PaymentID string }
type UnitOfWork interface { WithinTx(ctx context.Context, fn func(ctx context.Context) error) error }

// Puertos y repositorios
type PaymentRepository interface {
    Create(ctx context.Context, p PaymentIntent) error
    GetForUpdate(ctx context.Context, tenantID, id string) (PaymentIntent, error)
    Update(ctx context.Context, p PaymentIntent, expectedVersion int64) error
}
type AttemptRepository interface {
    Create(ctx context.Context, a PaymentAttempt) error
    Update(ctx context.Context, a PaymentAttempt) error
    ListByPayment(ctx context.Context, tenantID, paymentID string, after string, limit int) ([]PaymentAttempt, error)
}
type Clock interface { Now() time.Time }
type IDGenerator interface { NewID(prefix string) string }

// Adaptadores de salida: internal/payments/adapters/postgres
// Adaptadores de entrada: internal/payments/adapters/http
// Composition root: cmd/api y cmd/worker (construyen repositorios, casos de uso y handlers)

// Puerto de proveedor (puerto de salida): internal/providers
type Gateway interface {
    Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error)
}
type Amount struct { MinorUnits int64; Currency string }
type AuthorizeRequest struct { ProviderID, IdempotencyKey, PaymentID, Reference string; Amount Amount }
type OperationResult struct { Status string; ProviderReference string; FailureClass string }

// Esquema SQL
// identity_tenants(id, name, created_at) e identity_merchants(id, tenant_id, name, created_at) como semilla minima
// payments_payment_intents(id, tenant_id, merchant_id, amount_minor, currency, status, captured_minor, refunded_minor, reference, version, created_at, updated_at)
// payments_attempts(id, tenant_id, payment_id, provider_id, operation, status, provider_reference, failure_class, created_at, updated_at)
// payments_status_history(id, tenant_id, payment_id, attempt_id, from_status, to_status, reason, occurred_at)
```

**Tests**

- `internal/payments/domain/money_test.go`: importes validos, cero, negativo, moneda desconocida, decimales rechazados, suma y resta con desbordamiento.
- `internal/payments/domain/payment_intent_test.go`: transiciones validas e invalidas de autorizacion, bloqueo de UNKNOWN, reembolsos acumulados y conflicto de version.
- `internal/payments/application/payment_service_test.go`: crear, autorizar con exito, rechazo y resultado incierto con repositorios en memoria y stub de proveedor.
- `tests/integration/payments_lifecycle_test.go` (Testcontainers PostgreSQL + API HTTP): aceptacion crear, consultar y autorizar; autorizacion rechazada; resultado incierto deja UNKNOWN; intentos paginados en orden; respuestas conformes a OpenAPI.
- `tests/integration/health_test.go`: /healthz y /readyz reflejan la disponibilidad de PostgreSQL.
- `tests/architecture/hexagonal_test.go`: `domain` y `application` no importan `adapters`, HTTP, SQL, Kafka ni otros modulos no permitidos; los adaptadores solo se construyen en `cmd`.

- [x] Crear la estructura del repositorio (`cmd/api`, `cmd/worker`, `internal/payments`, `internal/providers`, `internal/identity`, `internal/platform`, `migrations`, `contracts/openapi`, `tests/integration`, `docs/adr`, `.github/workflows`), `go.mod`, `compose.yaml` con PostgreSQL, `.golangci.yml` y `Makefile` con los comandos de verificacion.
- [x] Configurar CI con `go test ./...`, `go test -race ./...`, `go vet ./...`, golangci-lint y govulncheck.
- [x] Escribir `docs/adr/0001-monolito-modular-hexagonal.md` (modulos, capas domain/application/adapters, regla de dependencias y composition root), el threat model inicial en `docs/architecture/threat-model.md` y `AGENTS.md` con las reglas de la spec maestra.
- [x] Implementar `internal/payments/domain` (dinero, estados, `PaymentIntent`, errores de dominio) con sus pruebas unitarias y sin imports de infraestructura.
- [x] Agregar `tests/architecture/hexagonal_test.go` para que CI falle si `domain` o `application` importan adaptadores o tecnologia.
- [x] Crear las migraciones Goose de `identity_tenants`, `identity_merchants`, `payments_payment_intents`, `payments_attempts` y `payments_status_history` con `tenant_id`, restricciones de importe positivo y unicidad compuesta.
- [x] Implementar `internal/platform/postgres` (pool pgx, `UnitOfWork`, reloj e ID UUIDv7) y los repositorios sqlc de pagos con versionado optimista.
- [x] Implementar `PaymentService.CreatePayment`, `AuthorizePayment`, `GetPayment` y `ListAttempts` con transacciones cortas y el puerto `providers.Gateway` con stub en memoria.
- [x] Exponer los endpoints HTTP de la fase con errores RFC 9457, paginacion de intentos, `/healthz`, `/readyz`, logs JSON con request ID y autenticacion de desarrollo por token.
- [x] Publicar `contracts/openapi/nexo.yaml` con los endpoints de la fase y validar las respuestas contra el contrato en las pruebas de integracion.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Captura, cancelacion y bloqueo por UNKNOWN

Entrega la captura unica del importe completo, la cancelacion, el estado UNKNOWN cuando el resultado del proveedor es incierto y el bloqueo de operaciones incompatibles, con concurrencia real contra PostgreSQL.

**Contracts**

```go
// API HTTP
// POST /v1/payments/{id}/capture -> 200 Payment | 202 Payment
// POST /v1/payments/{id}/cancel  -> 200 Payment | 202 Payment
// 409 con code STATE_CONFLICT cuando la transicion no es valida o ya existe una captura

// Dominio
func (p *PaymentIntent) BeginCapture(attemptID string, amount Money, now time.Time) error
func (p *PaymentIntent) ApplyCapture(attemptID string, result AttemptResult, now time.Time) error
func (p *PaymentIntent) BeginCancel(attemptID string, now time.Time) error
func (p *PaymentIntent) ApplyCancel(attemptID string, result AttemptResult, now time.Time) error

// Aplicacion
func (s *PaymentService) CapturePayment(ctx context.Context, cmd PaymentOperationCommand) (PaymentIntent, error)
func (s *PaymentService) CancelPayment(ctx context.Context, cmd PaymentOperationCommand) (PaymentIntent, error)
type PaymentOperationCommand struct { TenantID, PaymentID string }

// Puerto de proveedor
type Gateway interface {
    Capture(ctx context.Context, req CaptureRequest) (OperationResult, error)
    Cancel(ctx context.Context, req CancelRequest) (OperationResult, error)
}
type CaptureRequest struct { ProviderID, IdempotencyKey, PaymentID string; Amount Amount }
type CancelRequest struct { ProviderID, IdempotencyKey, PaymentID string }

// Esquema SQL
// payments_attempts: indice unico parcial (tenant_id, payment_id) WHERE operation = 'CAPTURE' AND status IN ('PENDING','SUCCEEDED')
// payments_payment_intents: CHECK (captured_minor >= 0 AND captured_minor <= amount_minor), CHECK (refunded_minor <= captured_minor)
```

**Tests**

- `internal/payments/domain/payment_intent_test.go`: captura unica, captura parcial rechazada, cancelacion desde CREATED y AUTHORIZED, transiciones invalidas, UNKNOWN bloquea operaciones incompatibles y reembolsos acumulados.
- `tests/integration/payments_capture_test.go`: dos capturas concurrentes sobre PostgreSQL real dejan una sola captura confirmada y un 409; captura parcial rechazada; cancelar tras capturar rechazado; resultado incierto del stub deja el pago UNKNOWN y las operaciones incompatibles responden 409.
- `internal/payments/application/payment_service_test.go`: captura, cancelacion y resultado incierto con dobles en memoria.

- [ ] Implementar en el dominio la captura unica completa, la cancelacion y el paso a UNKNOWN con sus pruebas de transiciones validas e invalidas.
- [ ] Agregar a la migracion el indice unico parcial de captura activa y las restricciones CHECK de importes capturado y reembolsado.
- [ ] Implementar `CapturePayment` y `CancelPayment` reutilizando el patron transaccional de `AuthorizePayment` en `internal/payments/application`.
- [ ] Extender el stub de proveedor con escenarios configurables de exito, rechazo y resultado incierto para captura y cancelacion.
- [ ] Exponer `POST /v1/payments/{id}/capture` y `POST /v1/payments/{id}/cancel` con respuestas 200, 202 y 409, y actualizar `contracts/openapi/nexo.yaml`.
- [ ] Escribir las pruebas de integracion de concurrencia de captura, cancelacion y bloqueo por UNKNOWN contra PostgreSQL con Testcontainers.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Run `/openspec-apply-change` to implement the next phase: Phase 2 (Captura, cancelacion y bloqueo por UNKNOWN).

El pago viaja sin duplicarse y el dominio llega a meta sin despeinarse. 🐢 💨
