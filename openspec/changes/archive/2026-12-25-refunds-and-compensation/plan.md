---
name: "refunds-and-compensation"
description: "Reembolsos parciales concurrentes con reserva y asientos compensatorios"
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
last_implementation_at: "2026-12-25T23:44:13Z"
---

# Reembolsos y compensacion

## Goal

Permitir reembolsos parciales y totales seguros sobre pagos capturados: reserva atomica del importe bajo concurrencia, clave de idempotencia estable, conservacion de la reserva ante resultados inciertos, asientos compensatorios y resolucion por evidencia.

## Decisions

- Arquitectura hexagonal: reembolsos vive dentro de `internal/payments` como parte del agregado de pago (`domain`, `application` y `adapters`) y usa el puerto `LedgerPoster` del modulo ledger; no accede a tablas de ledger.
- La reserva es un UPDATE condicional atomico sobre la fila del pago (`refunded_minor + refunded_reserved_minor + amount <= captured_minor`) reforzado con un CHECK en base de datos; se descartan locks en aplicacion.
- La comision se revierte en proporcion al importe reembolsado con aritmetica entera y el resto en el ultimo reembolso; se descarta redondear con float.
- Un reembolso incierto (UNKNOWN) conserva su reserva hasta que la evidencia confirme exito o ausencia de efecto; se descarta liberar la reserva por timeout.
- La clave de idempotencia enviada al proveedor deriva del `refund_id`; se descarta generar una clave nueva en cada reintento.
- El estado del pago se deriva de los reembolsos liquidados (PARTIALLY_REFUNDED o REFUNDED) y no de los solo reservados; se descarta marcar REFUNDED con reservas pendientes.
- Tras confirmar la reserva, la llamada al proveedor y la liquidacion usan un contexto desacoplado de la cancelacion del cliente; un proceso que muere deja el reembolso en `PROCESSING` y el worker lo recupera con la misma clave estable.
- La comision a revertir se lee del asiento de captura publicado mediante el puerto de ledger, no se recalcula con la configuracion vigente de comisiones.
- Out of scope: reembolsos fuera de la ventana del proveedor, reembolsos a otro medio de pago, disputas o chargebacks y reembolsos manuales de comision.

## Phases

### Phase 1: Reembolso parcial y total con reserva concurrente

Entrega la solicitud de reembolso idempotente, la reserva atomica del importe, la llamada al proveedor con clave estable, el asiento compensatorio en la misma transaccion y la consulta de reembolsos.

**Contracts**

```go
// Dominio: internal/payments/domain
type RefundStatus string // PENDING, PROCESSING, SUCCEEDED, FAILED, UNKNOWN
type Refund struct {
    ID, TenantID, PaymentID, ProviderID string
    Amount, ReservedAmount Money; Status RefundStatus
    ProviderReference string; FailureClass FailureClass
    Reason string; CreatedAt, UpdatedAt time.Time
}
func (p *PaymentIntent) ReserveRefund(refundID string, amount Money, now time.Time) error
func (p *PaymentIntent) SettleRefund(refundID string, amount Money, now time.Time) error
func (p *PaymentIntent) ReleaseRefund(refundID string, amount Money, now time.Time) error

// Aplicacion: internal/payments/application
func (s *PaymentService) RefundPayment(ctx context.Context, cmd RefundPaymentCommand) (Refund, error)
func (s *PaymentService) GetRefund(ctx context.Context, tenantID, refundID string) (Refund, error)
func (s *PaymentService) ListRefunds(ctx context.Context, tenantID, paymentID, after string, limit int) (Page[Refund], error)
type RefundPaymentCommand struct { TenantID, PaymentID, IdempotencyKey string; Amount Money; Reason string }

// Puerto de proveedor
type Gateway interface { Refund(ctx context.Context, req RefundRequest) (OperationResult, error) }
type RefundRequest struct { ProviderID, IdempotencyKey, PaymentID, RefundID string; Amount Amount }

// API HTTP
// POST /v1/payments/{id}/refunds {amount, reason} -> 201 Refund | 202 Refund (Idempotency-Key obligatorio)
// GET  /v1/payments/{id}/refunds -> 200 pagina
// GET  /v1/refunds/{id} -> 200 Refund

// Esquema SQL
// payments_payment_intents: refunded_minor y refunded_reserved_minor con CHECK (refunded_minor + refunded_reserved_minor <= captured_minor)
// payments_refunds(id, tenant_id, payment_id, provider_id, amount_minor, currency, status, provider_reference,
//   failure_class, reason, created_at, updated_at)
// payments_idempotency_keys: operation = 'refund' con la clave de la solicitud
```

**Tests**

- `internal/payments/domain/refund_test.go`: reserva, liquidacion y liberacion; transiciones de estado del pago a PARTIALLY_REFUNDED y REFUNDED solo con liquidados; reembolso que excede lo capturado se rechaza.
- `tests/integration/refunds_concurrency_test.go` (PostgreSQL real + API HTTP): dos reembolsos concurrentes de 60000 sobre 100000 dejan uno aceptado y uno con 409; diez reembolsos concurrentes de 20000 aceptan como maximo cinco; la misma clave y payload devuelven el mismo reembolso; respuesta perdida del proveedor deja el reembolso UNKNOWN con la reserva intacta y rechaza nuevos reembolsos que excedan lo disponible; el asiento compensatorio existe una sola vez y esta balanceado.

- [x] Crear las migraciones de `payments_refunds` y las columnas de reserva y reembolso con sus restricciones CHECK.
- [x] Implementar en el dominio `Refund`, reserva, liquidacion y liberacion con sus pruebas unitarias.
- [x] Implementar `RefundPayment`, `GetRefund` y `ListRefunds` con reserva atomica, idempotencia y llamada al proveedor fuera de la transaccion.
- [x] Invocar `LedgerPoster.RecordRefund` en la misma transaccion que liquida el reembolso y publicar `payment.refunded.v1` o `payment.partially_refunded.v1`.
- [x] Exponer los endpoints de reembolsos con respuestas 201, 202 y 409 y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de concurrencia, idempotencia, resultado incierto y asiento compensatorio con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Resolucion de reembolsos inciertos

Entrega la recuperacion de reembolsos UNKNOWN consultando el estado en el proveedor, la resolucion por evidencia desde conciliacion y la liberacion o liquidacion de la reserva sin duplicar asientos.

**Contracts**

```go
// Aplicacion: internal/payments/application
func (s *PaymentService) ResolveRefundFromEvidence(ctx context.Context, cmd ResolveRefundCommand) error
type ResolveRefundCommand struct { TenantID, RefundID, ProviderReference, Outcome string } // SETTLED, FAILED
func (s *RecoveryService) ResolveUnknownRefunds(ctx context.Context, limit int) (RecoveryReport, error)

// Integracion con conciliacion
// reconciliation.application.PaymentResolver usa ResolveRefundFromEvidence para evidencia REFUND_SETTLED y REFUND_FAILED
// El evento de reembolso se publica una sola vez aunque la evidencia se procese dos veces
```

**Tests**

- `tests/integration/refund_recovery_test.go`: el proveedor procesa el reembolso y pierde la respuesta; el reembolso queda UNKNOWN con reserva; la recuperacion consulta `GetStatus` con la clave del reembolso y lo liquida con un solo asiento; si la evidencia externa confirma que no se proceso, la reserva se libera y el importe vuelve a estar disponible; procesar la misma evidencia dos veces no duplica estado, asiento ni evento.

- [x] Implementar `ResolveRefundFromEvidence` con liquidacion o liberacion atomica de la reserva y asiento compensatorio idempotente.
- [x] Extender `RecoveryService` con `ResolveUnknownRefunds` usando `GetStatus` y la clave del reembolso.
- [x] Conectar la resolucion de reembolsos con el contrato `PaymentResolver` de reconciliacion.
- [x] Publicar los eventos de reembolso solo en la transaccion que liquida el reembolso.
- [x] Escribir las pruebas de integracion de recuperacion, liberacion de reserva, evidencia duplicada y evento unico.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 3: Correcciones de revision independiente

Corrige los dos bloqueantes detectados antes de archivar: reembolsos `PROCESSING` atascados y reversion de comision dependiente de configuracion mutable.

**Tests**

- `internal/payments/application/refund_recovery_test.go`: resolucion por evidencia de reembolsos `PROCESSING`, recuperacion por `GetStatus`, reintento con clave estable cuando el proveedor no conoce el reembolso y conservacion de reserva si el reintento es incierto; reversión con la comision del asiento de captura tras cambiar la configuracion de comisiones.
- `internal/ledger/application/ledger_service_test.go`: `PostedCaptureFee` lee la comision del asiento de captura y devuelve cero cuando la captura no tuvo comision.
- `tests/integration/refund_recovery_test.go`: la liquidacion sobrevive a la cancelacion del llamador tras reservar; el worker recupera un reembolso `PROCESSING` atascado reintentando con la misma clave; un reembolso total revierte la comision realmente publicada aunque la configuracion haya cambiado.

- [x] Desacoplar la llamada al proveedor y la liquidacion del contexto de la peticion tras confirmar la reserva, y completar la idempotencia si el reembolso ya es final.
- [x] Recuperar tambien reembolsos `PROCESSING` con `ListOpenRefunds`/`ResolveOpenRefunds`, reintentando con la clave estable si el proveedor no los conoce y permitiendo evidencia desde `PROCESSING`.
- [x] Resolver registros de idempotencia de reembolso en `RecoverPending` completando la respuesta almacenada cuando el reembolso llega a estado final.
- [x] Exponer `PostedCaptureFee` en el puerto de ledger y usarlo en la liquidacion de reembolsos en lugar de recalcular la comision con la configuracion vigente.
- [x] Escribir pruebas unitarias y de integracion de cancelacion tras reservar, `PROCESSING` atascado y cambio de configuracion de comisiones.
- [x] Verificar typecheck, lint, pruebas con `-race` e integracion completa con `make verify`.

## Next step

All phases are implemented and review blockers are fixed. Re-run the independent review and archive the change with `/opsx-archive` (or `/openspec-archive-change`).

Reembolsar sin pasarse del saldo ni duplicar la devolucion. 🐢 💨
