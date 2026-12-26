---
name: "risk-management-engine"
description: "Reglas deterministas de riesgo con explicacion y auditoria"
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
last_implementation_at: "2026-12-26T14:00:09Z"
---

# Motor de riesgo deterministico

## Goal

Evaluar cada autorizacion con reglas deterministas y versionadas de monto, frecuencia y comercio, devolviendo ALLOW, DENY o REVIEW con una explicacion auditable. Las operaciones denegadas nunca llegan al proveedor y las retenidas se revisan manualmente.

## Decisions

- Arquitectura hexagonal: riesgo es un modulo con dominio de reglas puro, `RiskService` como puerto de entrada y `RiskPolicyStore` y `RiskDecisionStore` como puertos de salida; pagos lo invoca por su contrato de aplicacion.
- La evaluacion es una funcion pura `Evaluate(input, policy, history)`; se descartan modelos o servicios externos en la decision.
- Las politicas se versionan con estados DRAFT, ACTIVE y ARCHIVED; editar crea una version nueva y se descarta modificar una activa.
- El historial de frecuencia se calcula desde los pagos confirmados del tenant en la ventana configurada a traves del contrato de pagos; se descartan contadores en memoria.
- DENY deja el pago en CREATED y devuelve 422 con problema `risk-denied`; REVIEW deja el pago en CREATED con una revision abierta y devuelve 202; se descarta inventar un estado de pago nuevo.
- La aprobacion o rechazo de una revision exige rol operator o admin y se audita; se descarta la aprobacion automatica por tiempo.
- Out of scope: scoring con aprendizaje automatico, listas externas de sanciones, verificacion de identidad (KYC) y reglas por dispositivo.

## Phases

### Phase 1: Evaluacion determinista integrada en la autorizacion

Entrega el dominio de reglas, la evaluacion antes de rutear, las decisiones persistidas con explicacion, la retencion por REVIEW y la resolucion manual auditada.

**Contracts**

```go
// Dominio: internal/risk/domain
type Decision string // ALLOW, DENY, REVIEW
type PolicyStatus string // DRAFT, ACTIVE, ARCHIVED
type RuleType string // MAX_AMOUNT, MAX_AMOUNT_WINDOW, MAX_COUNT_WINDOW, BLOCKED_MERCHANT, REVIEW_ABOVE_AMOUNT
type Rule struct { ID string; Type RuleType; Threshold int64; WindowSeconds int; MerchantID string }
type Policy struct { ID, TenantID string; Version int; Status PolicyStatus; Rules []Rule; CreatedAt time.Time; ActivatedAt *time.Time }
type Input struct { TenantID, MerchantID, PaymentID string; AmountMinor int64; Currency string; Now time.Time }
type History struct { WindowAmountMinor int64; WindowCount int }
type Explanation struct { RuleID string; RuleType RuleType; Reason string }
type Result struct { Decision Decision; Explanations []Explanation }
func Evaluate(input Input, policy Policy, history History) (Result, error)

// Aplicacion: internal/risk/application
type RiskService struct { /* ... */ }
func (s *RiskService) Evaluate(ctx context.Context, cmd EvaluateCommand) (Result, error)
func (s *RiskService) Review(ctx context.Context, cmd ReviewCommand) error
type EvaluateCommand struct { TenantID, MerchantID, PaymentID string; AmountMinor int64; Currency string }
type ReviewCommand struct { TenantID, PaymentID, Actor, Decision, Reason string }
type HistorySource interface { History(ctx context.Context, tenantID, merchantID string, from, to time.Time) (History, error) }

// Integracion con pagos
// AuthorizePayment evalua riesgo antes de rutear: ALLOW continua, DENY devuelve 422 RISK_DENIED, REVIEW devuelve 202 con el pago en CREATED

// API HTTP
// POST /v1/payments/{id}/risk-review {decision: APPROVE|REJECT, reason} -> 200 Payment (roles operator, admin)
// GET  /v1/payments/{id} incluye risk: {decision, policy_id, policy_version, explanations}

// Esquema SQL
// risk_policies(id, tenant_id, version, status, rules jsonb, created_at, activated_at, UNIQUE (tenant_id, version))
// risk_decisions(id, tenant_id, payment_id, policy_id, policy_version, decision, explanations jsonb, input jsonb, created_at)
// risk_reviews(payment_id, tenant_id, status, actor, reason, resolved_at) con status OPEN, APPROVED o REJECTED
```

**Tests**

- `internal/risk/domain/evaluate_test.go`: limite por transaccion, limite de frecuencia, monto acumulado en ventana, comercio bloqueado, umbral de revision, determinismo y explicaciones.
- `tests/integration/risk_authorize_test.go` (PostgreSQL + API HTTP + simulador): un pago sobre el limite recibe 422, no llega al proveedor y registra la decision; un pago dentro de limites recibe ALLOW y llega al proveedor; un pago en REVIEW responde 202 y queda en CREATED hasta que un operator lo aprueba o rechaza; un viewer recibe 403; la aprobacion queda auditada.

- [x] Crear las migraciones de politicas, decisiones y revisiones de riesgo con la unicidad de version por tenant.
- [x] Implementar el dominio de reglas y `Evaluate` con sus pruebas de tabla.
- [x] Implementar `RiskService.Evaluate` y `Review` con repositorios sqlc y el puerto `HistorySource` conectado al contrato de pagos.
- [x] Integrar la evaluacion en `AuthorizePayment` antes de rutear, con los resultados 422 y 202 descritos.
- [x] Exponer `POST /v1/payments/{id}/risk-review` y anadir el bloque `risk` al detalle del pago en `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de denegacion, revision, aprobacion, rechazo y RBAC con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Gestion versionada de politicas de riesgo

Entrega los endpoints para consultar, crear borradores y activar versiones de la politica de riesgo, con inmutabilidad de versiones activas.

**Contracts**

```go
// API HTTP
// GET  /v1/risk/policies?status= -> 200 {"data":[Policy]}
// POST /v1/risk/policies {rules, copy_from?} -> 201 Policy (DRAFT)
// POST /v1/risk/policies/{id}/activate -> 200 Policy

// Aplicacion
func (s *RiskService) CreateDraft(ctx context.Context, cmd CreateRiskPolicyCommand) (Policy, error)
func (s *RiskService) Activate(ctx context.Context, tenantID, policyID, actor string) (Policy, error)
func (s *RiskService) ActivePolicy(ctx context.Context, tenantID string) (Policy, error)
type CreateRiskPolicyCommand struct { TenantID string; Rules []Rule; CopyFrom string }
```

**Tests**

- `tests/integration/risk_policies_test.go`: crear borrador, activarlo y archivar el anterior; las siguientes evaluaciones usan la nueva version; las decisiones previas conservan su version; una regla invalida se rechaza; un viewer no puede activar politicas.

- [ ] Implementar `CreateDraft`, `Activate` y `ActivePolicy` con validacion de reglas, umbrales y ventanas.
- [ ] Exponer los endpoints de politicas con errores RFC 9457 y actualizar `contracts/openapi/nexo.yaml`.
- [ ] Escribir las pruebas de integracion del ciclo de vida de versiones y RBAC con Testcontainers.
- [ ] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Implement Phase 2: versioned risk policy management API (`CreateDraft`, `Activate`, `ActivePolicy`, endpoints and integration tests).

Reglas claras, decisiones explicadas y ni un euro fuera de limite llega al proveedor. 🐢 💨
