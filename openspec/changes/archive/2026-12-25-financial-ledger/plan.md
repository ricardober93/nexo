---
name: "financial-ledger"
description: "Libro mayor de partida doble inmutable y balanceado"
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
last_implementation_at: "2026-12-25T22:47:40Z"
---

# Libro mayor de partida doble

## Goal

Registrar cada captura y cada reembolso confirmado como asientos inmutables de partida doble en la misma transaccion que el cambio de estado del pago. Al terminar, cualquier saldo puede explicarse por sus postings y ningun pago confirmado existe sin asiento.

## Decisions

- El modulo `internal/ledger` sigue arquitectura hexagonal: dominio contable puro, `LedgerService` como puerto de entrada, `LedgerPoster` como puerto de salida para otros modulos y adaptador PostgreSQL propio en `adapters/postgres`.
- El asiento se escribe en la misma transaccion que confirma el pago, llamando al contrato de aplicacion del modulo ledger dentro del `UnitOfWork`; se descarta consumir el ledger desde Kafka porque el broker no es fuente de verdad.
- Cada asiento tiene una sola moneda y postings con direccion DEBIT o CREDIT e importe positivo en unidades menores; se descarta el importe con signo.
- Inmutabilidad garantizada por permisos y triggers de base de datos; las correcciones se hacen con un asiento de reversion que referencia al original.
- Cuentas por tenant y moneda: clearing del proveedor, pasivo del comercio y comision de la plataforma; el saldo se calcula sumando postings, sin tabla de saldos desnormalizada en el MVP.
- La comision se fija al capturar y se revierte en proporcion al reembolso, dejando el resto para el ultimo reembolso; se descarta redondear con float.
- La referencia unica por tenant, tipo de origen e identificador de origen impide duplicar postings ante replays.
- Out of scope: conversion entre monedas, cierre contable por periodos, saldos desnormalizados, reportes contables y conciliacion bancaria.

## Phases

### Phase 1: Asiento de captura atomico con el pago

Entrega las cuentas, el asiento de captura con comision, la reversion y la consulta de asientos por API, integrados en la transaccion de captura del pago.

**Contracts**

```go
// Dominio: internal/ledger/domain
type AccountType string // PROVIDER_CLEARING, MERCHANT_PAYABLE, PLATFORM_FEE_REVENUE
type Direction string   // DEBIT, CREDIT
type Money struct { MinorUnits int64; Currency string }
type Posting struct { AccountID string; Direction Direction; Amount Money }
type JournalEntry struct {
    ID string; TenantID string; Currency string
    SourceType string; SourceID string; ReversalOf string
    Description string; Postings []Posting; CreatedAt time.Time
}
func NewJournalEntry(id, tenantID, sourceType, sourceID, reversalOf, description string, postings []Posting) (JournalEntry, error)
func (e JournalEntry) IsBalanced() bool

// Aplicacion: internal/ledger/application
type LedgerService struct { /* ... */ }
func (s *LedgerService) RecordCapture(ctx context.Context, cmd RecordCaptureCommand) (JournalEntry, error)
func (s *LedgerService) ReverseEntry(ctx context.Context, cmd ReverseEntryCommand) (JournalEntry, error)
func (s *LedgerService) ListEntries(ctx context.Context, q ListEntriesQuery) (Page[JournalEntry], error)
func (s *LedgerService) AccountBalance(ctx context.Context, tenantID, accountID string) (Money, error)

type RecordCaptureCommand struct {
    TenantID, PaymentID, CaptureOperationID, ProviderID, MerchantID string
    Amount, Fee Money
}
type ReverseEntryCommand struct { TenantID, EntryID, Reason string }
type ListEntriesQuery struct { TenantID string; AccountID, PaymentID, SourceID string; From, To *time.Time; Cursor string; Limit int }

// Puerto que consume payments: internal/payments/application
type LedgerPoster interface {
    RecordCapture(ctx context.Context, cmd ledgerapp.RecordCaptureCommand) (ledgerdomain.JournalEntry, error)
}

// API HTTP
// GET /v1/ledger/entries?account_id=&payment_id=&from=&to=&cursor=&limit= -> 200 {"data":[JournalEntry],"next_cursor":"..."}
// JournalEntry: {id, currency, source_type, source_id, reversal_of, description, postings:[{account_id,direction,amount}], created_at}

// Esquema SQL
// ledger_accounts(id, tenant_id, type, scope_ref, currency, created_at, UNIQUE (tenant_id, type, scope_ref, currency))
// ledger_journal_entries(id, tenant_id, currency, source_type, source_id, reversal_of, description, created_at, UNIQUE (tenant_id, source_type, source_id))
// ledger_postings(id, entry_id, account_id, direction, amount_minor, CHECK (amount_minor > 0))
// Trigger diferido que rechaza asientos desbalanceados o con monedas distintas; triggers que prohiben UPDATE y DELETE
```

**Tests**

- `internal/ledger/domain/journal_entry_test.go`: asiento balanceado, desbalanceado, monedas mezcladas, posting con importe no positivo y reversion con signos opuestos.
- `internal/ledger/application/ledger_service_test.go`: captura de 100000 con comision de 3000 reparte 97000 y 3000; replay del mismo origen devuelve el asiento existente; reversion equilibra de nuevo.
- `tests/integration/ledger_capture_test.go` (PostgreSQL real): la captura deja pago CAPTURED y asiento en la misma transaccion; un fallo del asiento revierte la captura; la base rechaza asientos desbalanceados, UPDATE y DELETE; replay no duplica; la consulta paginada respeta filtros y tenant.

- [x] Crear las migraciones de `ledger_accounts`, `ledger_journal_entries` y `ledger_postings` con la unicidad de origen y los triggers de balance e inmutabilidad.
- [x] Implementar el dominio contable con validacion de moneda unica, balance y reversion, y sus pruebas unitarias.
- [x] Implementar `LedgerService.RecordCapture`, `ReverseEntry`, `ListEntries` y `AccountBalance` con repositorios sqlc siguiendo el patron de `internal/payments/adapters/postgres`.
- [x] Definir el puerto `LedgerPoster` en `internal/payments/application` e invocarlo dentro de la transaccion de captura, antes del commit.
- [x] Resolver la comision de captura desde la configuracion del tenant y proveedor, con valores por defecto documentados.
- [x] Exponer `GET /v1/ledger/entries` con paginacion, filtros y errores RFC 9457, y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de atomicidad, inmutabilidad, replay y aislamiento por tenant contra PostgreSQL con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Asientos compensatorios de reembolso

Entrega el asiento de reembolso con reduccion proporcional de comision, listo para que la capacidad de reembolsos lo invoque en su misma transaccion.

**Contracts**

```go
// Aplicacion: internal/ledger/application
func (s *LedgerService) RecordRefund(ctx context.Context, cmd RecordRefundCommand) (JournalEntry, error)
type RecordRefundCommand struct {
    TenantID, PaymentID, RefundID, ProviderID, MerchantID string
    Amount Money
    CapturedAmount Money
    CapturedFee Money
    AlreadyRefundedAmount Money
    AlreadyReversedFee Money
}
func RefundFeeReversal(capturedFee, capturedAmount, alreadyRefunded, alreadyReversedFee, refundAmount Money) (Money, error)

// Puerto que consume payments o refunds: internal/payments/application
type LedgerPoster interface {
    RecordRefund(ctx context.Context, cmd ledgerapp.RecordRefundCommand) (ledgerdomain.JournalEntry, error)
}

// Esquema SQL
// Sin cambios de tablas; se reutilizan ledger_journal_entries y ledger_postings con source_type = 'refund'
```

**Tests**

- `internal/ledger/domain/refund_test.go`: reembolso parcial de 25000 sobre 100000 con comision 3000 revierte 750; reembolsos sucesivos agotan la comision exactamente; reembolso total revierte el resto.
- `tests/integration/ledger_refund_test.go`: dos reembolsos del mismo pago generan asientos balanceados con referencias unicas; procesar dos veces el mismo reembolso no duplica postings.

- [x] Implementar `RefundFeeReversal` con aritmetica entera y prueba de que la suma de reversiones de comision nunca excede la comision capturada.
- [x] Implementar `RecordRefund` con las cuentas de clearing, pasivo del comercio y comision, dentro de la misma transaccion del llamador.
- [x] Agregar la referencia `source_type = 'refund'` y su unicidad a las pruebas de replay.
- [x] Escribir las pruebas de integracion de asientos compensatorios y replay contra PostgreSQL con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Cada debito tiene su credito y cada centimo su recibo. 🐢 💨
