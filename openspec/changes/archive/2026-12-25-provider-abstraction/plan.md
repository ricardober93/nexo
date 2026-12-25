---
name: "provider-abstraction"
description: "Puerto de proveedor y simuladores contractuales"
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
last_implementation_at: "2026-12-25T19:35:07Z"
---

# Puerto de proveedor y simuladores

## Goal

Definir un puerto comun de proveedor y tres simuladores con estado persistente, idempotencia, latencia y fallos configurables, de modo que el dominio de pagos funcione igual con cualquier proveedor y sea posible probar fallos sin dinero real.

## Decisions

- Arquitectura hexagonal: `providers.Gateway` es el puerto de salida del modulo providers; el adaptador HTTP y los simuladores son adaptadores externos y el dominio de pagos no los importa.
- Un unico binario `cmd/provider-simulator` sirve tres proveedores simulados con identidad y configuracion propias; se descartan tres binarios duplicados porque comparten el mismo contract suite.
- Cada simulador persiste sus operaciones en el esquema `simulator` de PostgreSQL; se descarta la memoria en proceso para que un reinicio no pierda idempotencia.
- El puerto `providers.Gateway` usa tipos propios (`providers.Amount`, `OperationResult`, `providers.Error`) y no importa el dominio de pagos; se descarta reutilizar tipos del dominio para no acoplar adaptadores.
- Los errores se clasifican en `NO_EFFECT`, `DEFINITIVE_FAILURE` y `UNKNOWN_OUTCOME`; la aplicacion de pagos decide con esa clase.
- La latencia y los fallos se configuran por proveedor mediante la API de control del simulador y por flags; se descarta aleatoriedad no reproducible.
- El adaptador HTTP implementa el puerto y se prueba con un contract suite compartido; se descartan pruebas distintas por simulador.
- Out of scope: proveedores reales, credenciales reales, webhooks entrantes de proveedores y verificacion de firmas de proveedores.

## Phases

### Phase 1: Simuladores y contract suite

Entrega el binario de simulacion con tres proveedores, su estado persistente, idempotencia, consulta de estado, estado de cuenta, inyeccion de fallos y un contract suite que los tres deben superar.

**Contracts**

```go
// Puerto: internal/providers
type Gateway interface {
    Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error)
    Capture(ctx context.Context, req CaptureRequest) (OperationResult, error)
    Cancel(ctx context.Context, req CancelRequest) (OperationResult, error)
    Refund(ctx context.Context, req RefundRequest) (OperationResult, error)
    GetStatus(ctx context.Context, req StatusRequest) (OperationResult, error)
    Capabilities(ctx context.Context) (Capabilities, error)
}
type Amount struct { MinorUnits int64; Currency string }
type ErrorClass string // NO_EFFECT, DEFINITIVE_FAILURE, UNKNOWN_OUTCOME
type Error struct { Class ErrorClass; Code string; Message string }
func (e *Error) Error() string
type Capabilities struct {
    ProviderID string; Currencies []string; Operations []string
    MinAmountMinor, MaxAmountMinor int64
}
type OperationResult struct { Status string; ProviderReference string; FailureClass string }
type AuthorizeRequest struct { ProviderID, IdempotencyKey, PaymentID, Reference string; Amount Amount }
type CaptureRequest struct { ProviderID, IdempotencyKey, PaymentID string; Amount Amount }
type CancelRequest struct { ProviderID, IdempotencyKey, PaymentID string }
type RefundRequest struct { ProviderID, IdempotencyKey, PaymentID, RefundID string; Amount Amount }
type StatusRequest struct { ProviderID, IdempotencyKey string }

// API de control y estado de cuenta del simulador
// POST /_simulator/{provider}/faults {operation, mode, remaining}
//   mode: DECLINE, UNAVAILABLE, DROP_RESPONSE, LATENCY
// GET  /_simulator/{provider}/operations/{idempotency_key}
// GET  /_simulator/{provider}/statements?from=&to= -> [{provider_reference, idempotency_key, operation, status, amount, currency, occurred_at}]

// Esquema SQL (simulator)
// simulator_operations(provider_id, idempotency_key, operation, request_hash bytea, amount_minor, currency, status,
//   provider_reference, created_at, updated_at, PRIMARY KEY (provider_id, idempotency_key))
// simulator_faults(provider_id, operation, mode, remaining, PRIMARY KEY (provider_id, operation))
```

**Tests**

- `tests/contract/providers`: una sola suite ejecutada contra los tres simuladores a traves del adaptador HTTP: autorizacion, captura, cancelacion y reembolso exitosos; replay idempotente; conflicto por misma clave con distinto payload; consulta de estado de clave existente y desconocida; capacidades; estado de cuenta por periodo.
- `cmd/provider-simulator/simulator_test.go` (Testcontainers PostgreSQL): latencia configurada, modos de fallo, conflicto de idempotencia y persistencia tras reiniciar el proceso.

- [x] Crear la migracion del esquema `simulator` y la configuracion del binario `cmd/provider-simulator` con los tres proveedores `alpha-pay`, `beta-pay` y `gamma-pay`.
- [x] Implementar el puerto `internal/providers` con sus tipos, errores clasificados y capacidades.
- [x] Implementar la maquina de estados de operaciones del simulador con idempotencia por clave, conflicto por payload distinto y consulta de estado.
- [x] Exponer los endpoints de operaciones del simulador y la API de control de latencia y fallos.
- [x] Exponer el estado de cuenta por periodo con las operaciones procesadas.
- [x] Escribir el contract suite compartido en `tests/contract/providers` y ejecutarlo contra los tres simuladores.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Adaptador HTTP y registro de proveedores

Entrega el adaptador HTTP que implementa el puerto contra los simuladores, el registro de proveedores configurable, el mapeo de errores HTTP y la sustitucion del stub en la API.

**Contracts**

```go
// internal/providers
type HTTPGateway struct { /* ... */ }
func (g *HTTPGateway) Authorize(ctx context.Context, req AuthorizeRequest) (OperationResult, error) // y demas operaciones del puerto

type Registry struct { /* ... */ }
func (r *Registry) Gateway(providerID string) (Gateway, error)
func (r *Registry) Capabilities(ctx context.Context, providerID string) (Capabilities, error)
func (r *Registry) List(ctx context.Context) ([]Capabilities, error)

type StatementClient interface {
    Statement(ctx context.Context, providerID string, from, to time.Time) ([]StatementLine, error)
}
type StatementLine struct {
    ProviderReference, IdempotencyKey, Operation, Status, Currency string
    AmountMinor int64; OccurredAt time.Time
}

// Configuracion: providers: [{id, base_url, timeout_ms, capabilities}]
// La API deja de usar el stub cuando hay proveedores configurados y mantiene el stub solo para pruebas
```

**Tests**

- `tests/contract/providers`: el contract suite pasa ahora usando `HTTPGateway` contra cada simulador, incluida la consulta de estado y el estado de cuenta.
- `internal/providers/http_gateway_test.go`: conexion rechazada se clasifica como `NO_EFFECT`; timeout despues de enviar se clasifica como `UNKNOWN_OUTCOME`; rechazo explicito como `DEFINITIVE_FAILURE`; clave distinta con mismo payload no es conflicto.
- `tests/integration/provider_flow_test.go`: API mas simulador en Testcontainers crean, autorizan y capturan un pago, y `GetStatus` recupera una operacion cuya respuesta se perdio.

- [x] Implementar `HTTPGateway` con timeouts, propagacion de contexto y mapeo de respuestas y errores a `OperationResult` y `providers.Error`.
- [x] Implementar `Registry` a partir de la configuracion, con validacion de proveedores duplicados y capacidades obligatorias.
- [x] Implementar `StatementClient` contra el endpoint de estado de cuenta del simulador para que lo use reconciliacion.
- [x] Conectar `Registry` en `cmd/api` y `cmd/worker` para sustituir el stub en ejecucion real, manteniendo el stub en pruebas.
- [x] Anadir a la configuracion de Compose los tres simuladores y sus URLs en la API.
- [x] Escribir las pruebas de mapeo de errores y el flujo API mas simulador con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Tres proveedores, un solo puerto y ningun contrato roto. 🐢 💨
