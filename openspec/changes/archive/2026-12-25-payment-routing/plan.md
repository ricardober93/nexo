---
name: "payment-routing"
description: "Seleccion determinista de proveedor con politicas versionadas"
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
last_implementation_at: "2026-12-26T03:09:17Z"
---

# Ruteo determinista de pagos

## Goal

Elegir el proveedor de cada autorizacion con una politica versionada, descartando proveedores incompatibles o no saludables y registrando una explicacion reproducible de la decision. Al terminar, cualquiera puede ver por que un pago fue a un proveedor concreto.

## Decisions

- Arquitectura hexagonal: `Route` puro en `domain`, `RoutingService` como puerto de entrada en `application`, `HealthSource` como puerto de salida y adaptadores HTTP y PostgreSQL en `adapters`.
- Cada politica elige una estrategia de ranking (`COST`, `LATENCY` o `SUCCESS_RATE`) con filtros de salud y limites; se descarta una formula de pesos libres porque complica la explicacion y la reproducibilidad.
- Las politicas activas son inmutables: editar crea una version nueva y archiva la anterior; se descarta modificar filas activas.
- El desempate es siempre por identificador de proveedor ascendente; se descarta el orden de llegada o el azar.
- La seleccion es una funcion pura sobre la entrada, la version de politica y un snapshot de metricas de proveedores; se descartan consultas ocultas dentro del dominio.
- El proveedor se elige al autorizar; captura, cancelacion y reembolso usan el proveedor de la autorizacion; se descarta re-rutear operaciones ya iniciadas.
- Las metricas de salud y exito se calculan a partir de las operaciones observadas en una ventana configurable (`NEXO_ROUTING_HEALTH_WINDOW_MS`) y del circuit breaker por proveedor (`NEXO_ROUTING_BREAKER_FAILURES`, `NEXO_ROUTING_BREAKER_OPEN_MS`); sin trafico se usan los valores por defecto configurados y se indican en la explicacion. Los costos fijos y variables salen de la configuracion de cada proveedor (`capabilities.cost_fixed_minor`, `capabilities.cost_bps`).
- Out of scope: aprendizaje automatico, experimentos A/B, costos negociados en tiempo real y ruteo por metodo de tarjeta.

## Phases

### Phase 1: Seleccion determinista y decision explicada

Entrega el motor de ruteo puro, la politica activa por defecto, el registro de decisiones y su integracion en la autorizacion, con consulta de la decision por pago.

**Contracts**

```go
// Dominio: internal/routing/domain
type Strategy string // COST, LATENCY, SUCCESS_RATE
type PolicyStatus string // DRAFT, ACTIVE, ARCHIVED
type Policy struct {
    ID, TenantID string; Version int; Status PolicyStatus
    Strategy Strategy; AllowedProviders []string
    MinSuccessRate float64; MaxLatencyP95Ms int
    CreatedAt time.Time; ActivatedAt *time.Time
}
type Candidate struct {
    ProviderID string; Currencies, Operations []string
    MinAmountMinor, MaxAmountMinor int64
    Healthy bool; SuccessRate float64; LatencyP95Ms int
    CostFixedMinor, CostBps int64
}
type RouteInput struct {
    TenantID, PaymentID, Operation string
    Amount Amount; RequiredOperations []string; Candidates []Candidate
}
type Exclusion struct { ProviderID, Reason string }
type Decision struct {
    ProviderID string; PolicyID string; PolicyVersion int
    Ranked []string; Excluded []Exclusion; Explanation string
}
func Route(input RouteInput, policy Policy) (Decision, error)

// Aplicacion: internal/routing/application
type RoutingService struct { /* ... */ }
func (s *RoutingService) Route(ctx context.Context, cmd RouteCommand) (Decision, error)
func (s *RoutingService) DecisionForPayment(ctx context.Context, tenantID, paymentID string) (Decision, error)
type RouteCommand struct { TenantID, PaymentID, Operation string; Amount Amount; RequiredOperations []string }
type HealthSource interface {
    Snapshot(ctx context.Context, tenantID string, providerIDs []string) ([]Candidate, error)
}

// API HTTP
// GET /v1/payments/{id}/routing -> 200 {provider_id, policy_id, policy_version, ranked, excluded, explanation}

// Esquema SQL
// routing_policies(id, tenant_id, version, status, strategy, config jsonb, created_at, activated_at, UNIQUE (tenant_id, version))
// routing_decisions(id, tenant_id, payment_id, operation, policy_id, policy_version, selected_provider_id, ranked jsonb, excluded jsonb, explanation, created_at)
```

**Tests**

- `internal/routing/domain/route_test.go`: descarte por moneda, operacion, limites y salud; ranking por costo, latencia y exito; desempate por identificador; misma entrada produce la misma decision; sin candidatos devuelve error.
- `tests/integration/routing_authorize_test.go` (PostgreSQL + API HTTP + simuladores): autorizar registra la decision y llama al proveedor elegido; dos autorizaciones con el mismo snapshot eligen el mismo proveedor; sin candidatos responde conflicto sin llamar a ningun proveedor; `GET /v1/payments/{id}/routing` devuelve la explicacion.

- [x] Crear las migraciones `routing_policies` y `routing_decisions` con la unicidad de version por tenant.
- [x] Implementar el dominio de ruteo con filtros, ranking, desempate y explicacion, y sus pruebas de tabla.
- [x] Sembrar una politica activa por defecto por tenant en la migracion o en el arranque de desarrollo.
- [x] Implementar `RoutingService.Route` y `DecisionForPayment` con el puerto `HealthSource` conectado al registro de proveedores.
- [x] Integrar la seleccion de proveedor en `AuthorizePayment` antes de crear el intento, reemplazando el proveedor fijo del stub.
- [x] Exponer `GET /v1/payments/{id}/routing` y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de seleccion, explicacion y ausencia de candidatos contra PostgreSQL y simuladores con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Gestion de politicas versionadas por API

Entrega los endpoints para crear borradores, activar versiones y consultar la politica activa, conservando inmutabilidad y trazabilidad de versiones.

**Contracts**

```go
// API HTTP
// GET  /v1/routing/policies?status= -> 200 {"data":[Policy]}
// POST /v1/routing/policies -> 201 Policy (DRAFT)
//   request: {strategy, allowed_providers, min_success_rate, max_latency_p95_ms, copy_from?}
// POST /v1/routing/policies/{id}/activate -> 200 Policy

// Aplicacion
func (s *RoutingService) CreateDraft(ctx context.Context, cmd CreatePolicyCommand) (Policy, error)
func (s *RoutingService) Activate(ctx context.Context, tenantID, policyID string) (Policy, error)
func (s *RoutingService) ActivePolicy(ctx context.Context, tenantID string) (Policy, error)
type CreatePolicyCommand struct {
    TenantID string; Strategy Strategy; AllowedProviders []string
    MinSuccessRate float64; MaxLatencyP95Ms int; CopyFrom string
}
```

**Tests**

- `tests/integration/routing_policies_test.go`: crear borrador, activarlo y archivar el anterior; editar una politica activa crea una version nueva; las decisiones previas conservan su version; validacion de estrategia y umbrales.

- [x] Implementar `CreateDraft`, `Activate` y `ActivePolicy` con validacion de estrategia, umbrales y proveedores permitidos.
- [x] Exponer los endpoints de politicas con errores RFC 9457 y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion del ciclo de vida de versiones contra PostgreSQL con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Elegir proveedor sin dados: misma entrada, misma decision, misma explicacion. 🐢 💨
