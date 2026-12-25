---
name: "multi-tenant-security"
description: "Autenticacion, RBAC, aislamiento por tenant y auditoria"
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
last_implementation_at: "2026-12-25T21:23:59Z"
---

# Seguridad multi-tenant

## Goal

Garantizar que cada tenant solo pueda autenticar y operar sobre sus propios recursos: operadores con OIDC/JWT, comercios con API keys hasheadas, autorizacion por rol y scope, aislamiento en aplicacion y PostgreSQL, limites de tasa y auditoria de cambios sensibles.

## Decisions

- Arquitectura hexagonal: identidad es un modulo con `TokenVerifier`, `APIKeyStore` y `AuditRecorder` como puertos; los demas modulos dependen de su contrato de aplicacion y nunca de sus tablas.
- JWT validado contra el JWKS del emisor OIDC configurable con algoritmos RS256 o ES256; en local un emisor de desarrollo emite tokens de prueba y Keycloak queda opcional en Compose; se descartan sesiones propias.
- API keys con formato `nexo_sk_<key_id>_<secret>`, busqueda por `key_id` y verificacion con argon2id en tiempo constante; se descarta almacenar la clave o un hash reversible.
- Roles de usuario `admin`, `operator` y `viewer`; scopes de API key por recurso (`payments:read`, `payments:write`, `ledger:read`, `reconciliation:read`, `reconciliation:write`, `webhooks:write`, `risk:write`); se descarta un permiso unico.
- El tenant se deriva solo del principal autenticado; toda consulta filtra por tenant y los recursos ajenos responden 404; se descarta aceptar tenant_id de la peticion.
- RLS activado en tablas con datos de tenant con `SET LOCAL app.tenant_id` por transaccion, ademas del filtro explicito en repositorios; se descarta confiar en una sola capa.
- Limite de tasa en proceso por tenant y API key con token bucket y una interfaz sustituible por Redis; se descarta un limite global.
- Out of scope: SSO empresarial, MFA, gestion de usuarios y contrasenas, rotacion automatica de claves y autorizacion por atributos.

## Phases

### Phase 1: Identidad, API keys y RBAC

Entrega la autenticacion de operadores con JWT y de comercios con API keys, la autorizacion por rol y scope en los endpoints existentes, la gestion de API keys y la auditoria de cambios sensibles.

**Contracts**

```go
// Dominio: internal/identity/domain
type Role string   // admin, operator, viewer
type Scope string  // payments:read, payments:write, ledger:read, reconciliation:read, reconciliation:write, webhooks:write, risk:write
type Principal struct { TenantID, Subject, MerchantID string; Roles []Role; Scopes []Scope; AuthMethod string }
type APIKey struct { ID, TenantID, MerchantID, Name string; Scopes []Scope; Prefix string; CreatedAt time.Time; RevokedAt, LastUsedAt *time.Time }
type AuditRecord struct { ID, TenantID, Actor, Action, ResourceType, ResourceID, Metadata string; CreatedAt time.Time }

// Aplicacion: internal/identity/application
type TokenVerifier interface { Verify(ctx context.Context, rawToken string) (Principal, error) }
type APIKeyService struct { /* ... */ }
func (s *APIKeyService) Create(ctx context.Context, cmd CreateAPIKeyCommand) (APIKey, string, error) // devuelve el secreto una sola vez
func (s *APIKeyService) Revoke(ctx context.Context, tenantID, keyID, actor string) error
func (s *APIKeyService) Authenticate(ctx context.Context, rawKey string) (Principal, error)
type Authorizer interface { Allow(p Principal, action string) error }
type AuditRecorder interface {
    Record(ctx context.Context, rec AuditRecord) error
}

// API HTTP
// Authorization: Bearer <jwt> para operadores; X-API-Key: nexo_sk_... para comercios
// GET  /v1/api-keys -> 200 {"data":[APIKey]}
// POST /v1/api-keys {merchant_id, name, scopes} -> 201 {api_key: APIKey, secret: "nexo_sk_..."} (rol admin)
// DELETE /v1/api-keys/{id} -> 204 (rol admin)

// Esquema SQL
// identity_tenants(id, name, created_at), identity_merchants(id, tenant_id, name, created_at)
// identity_memberships(tenant_id, subject, role, PRIMARY KEY (tenant_id, subject, role))
// identity_api_keys(id, tenant_id, merchant_id, name, prefix, secret_hash bytea, scopes text[], created_at, revoked_at, last_used_at)
// identity_audit_records(id, tenant_id, actor, action, resource_type, resource_id, metadata jsonb, created_at)
```

**Tests**

- `internal/identity/application/api_key_service_test.go`: la clave se muestra una vez y solo se persiste el hash; clave revocada no autentica; scopes y tenant se resuelven desde la clave.
- `tests/integration/security_auth_test.go` (PostgreSQL + API HTTP): token valido, expirado, manipulado y con algoritmo no permitido; creacion de API key con secreto mostrado una vez y auditoria sin secreto; viewer recibe 403 al capturar; API key sin scope recibe 403 al reembolsar; operator puede resolver una discrepancia.

- [x] Crear las migraciones de identidad, API keys y auditoria con `tenant_id` y unicidad compuesta.
- [x] Implementar `TokenVerifier` con JWKS, validacion de firma, emisor, audiencia y vigencia, y un emisor de desarrollo para pruebas y ejecucion local.
- [x] Implementar `APIKeyService` con argon2id, prefijo identificable, scopes, revocacion y registro de `last_used_at`.
- [x] Implementar el middleware de autenticacion que resuelve el `Principal` y el `Authorizer` por rol o scope en los endpoints existentes.
- [x] Exponer la gestion de API keys solo para rol admin y registrar cada creacion y revocacion en auditoria.
- [x] Sustituir la autenticacion de desarrollo por la nueva cadena de autenticacion en `cmd/api`.
- [x] Escribir las pruebas de integracion de autenticacion, RBAC y auditoria con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Aislamiento por tenant, RLS y limites

Entrega el filtrado obligatorio por tenant en todas las consultas, las politicas RLS como segunda linea de defensa, las respuestas 404 para recursos ajenos, los limites de tasa por tenant y la redaccion de secretos en logs.

**Contracts**

```go
// internal/platform/postgres
type TenantTx interface {
    WithinTenantTx(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error // SET LOCAL app.tenant_id
}

// internal/platform/httpx
func WithPrincipal(ctx context.Context, p identitydomain.Principal) context.Context
func PrincipalFrom(ctx context.Context) (identitydomain.Principal, bool)

// internal/platform/ratelimit
type RateLimiter interface { Allow(tenantID, keyID string) (allowed bool, retryAfter time.Duration) }
// Cabeceras en 429: Retry-After, X-RateLimit-Limit, X-RateLimit-Remaining

// Migracion
// Politicas RLS con USING (tenant_id = current_setting('app.tenant_id', true)) en payments_*, ledger_*, routing_*,
// reconciliation_*, webhooks_*, risk_*, identity_api_keys e identity_audit_records
```

**Tests**

- `tests/integration/tenant_isolation_test.go`: matriz de tenant A contra recursos del tenant B (pagos, intentos, ledger, politicas, runs, discrepancias, webhooks y riesgo) devuelve 404 en lectura y escritura; una conexion sin `app.tenant_id` no ve filas con RLS; las restricciones unicas compuestas permiten el mismo identificador de negocio en dos tenants.
- `tests/integration/rate_limit_test.go`: al superar el limite responde 429 con `Retry-After`; el consumo de un tenant no afecta a otro.
- `internal/platform/observability/redaction_test.go`: Authorization, X-API-Key y tokens aparecen redactados en logs y errores.

- [x] Hacer obligatorio el `tenant_id` en los repositorios de todos los modulos y derivarlo siempre del `Principal` en los handlers.
- [x] Implementar `WithinTenantTx` y aplicar las politicas RLS en todas las tablas con datos de tenant.
- [x] Devolver 404 en recursos de otro tenant y rechazar o ignorar un `tenant_id` distinto al autenticado en el cuerpo o la query.
- [x] Implementar el limitador de tasa por tenant y API key con cabeceras de reintento.
- [x] Redactar cabeceras y campos sensibles en logs, trazas y respuestas de error.
- [x] Escribir las pruebas de integracion de aislamiento, RLS, limites de tasa y redaccion con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Cada tenant en su casa y cada secreto bajo llave. 🐢 💨
