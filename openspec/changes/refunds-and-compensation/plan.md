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
last_implementation_at: "2026-12-25T23:25:06Z"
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

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Reembolsar sin pasarse del saldo ni duplicar la devolucion. 🐢 💨
