---
name: "reliable-webhooks"
description: "Entrega fiable de webhooks firmados con proteccion SSRF"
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
last_implementation_at: "2026-12-26T01:58:26Z"
---

# Webhooks fiables y firmados

## Goal

Notificar a los comercios los eventos confirmados mediante webhooks firmados con HMAC, persistidos y reintentables con backoff, con replay auditado y proteccion frente a destinos maliciosos. Al terminar, un endpoint que falla temporalmente recupera la entrega con el mismo event ID y una URL privada se rechaza.

## Decisions

- Arquitectura hexagonal: dominio de entrega y firma puro, `WebhookService` como puerto de entrada y adaptadores de salida para persistencia, despacho HTTP, resolucion DNS y lectura del outbox; se descarta llamar a HTTP desde el caso de uso.
- Las entregas nacen de eventos confirmados del outbox a traves del consumidor con inbox; se descarta notificar desde dentro de la transaccion del pago.
- Firma `Nexo-Signature: t=<unix>,v1=<hex>` con HMAC-SHA256 sobre `t + "." + cuerpo`; se descarta firmar solo el cuerpo sin timestamp.
- El secreto de firma se genera y se muestra una vez, y se guarda cifrado con AES-GCM usando una clave de entorno; se descarta guardarlo en claro o hasheado, porque se necesita para firmar.
- Reintentos con backoff exponencial y jitter hasta un maximo configurable, estado DEAD al agotarlos y replay que crea un nuevo intento con el mismo event ID; se descartan reintentos infinitos.
- Proteccion SSRF en el registro y en cada intento: solo HTTPS salvo allowlist de desarrollo, bloqueo de rangos privados, loopback, link-local, CGNAT y metadatos, conexion a la IP validada, sin redirecciones y con tamano maximo de respuesta; se descarta validar solo al registrar.
- Out of scope: webhooks entrantes, rotacion automatica de secretos, entrega ordenada garantizada por endpoint y firma asimetrica.

## Phases

### Phase 1: Registro de endpoints, firma y entrega con reintentos

Entrega el registro de endpoints con validacion de destino, la firma y verificacion HMAC, la generacion de entregas desde el outbox, el worker con backoff y la consulta de entregas.

**Contracts**

```go
// Dominio: internal/webhooks/domain
type Endpoint struct { ID, TenantID, MerchantID, URL string; EventTypes []string; SecretCiphertext []byte; Active bool; CreatedAt time.Time }
type DeliveryStatus string // PENDING, DELIVERED, DEAD
type Delivery struct {
    ID, TenantID, EndpointID, EventID, EventType string
    Payload []byte; Status DeliveryStatus; Attempts int
    NextAttemptAt time.Time; LastStatusCode int; LastError string; LastDurationMS int64
    CreatedAt time.Time; DeliveredAt *time.Time
}
type Signature struct { Timestamp int64; V1 string }
func Sign(secret []byte, timestamp int64, body []byte) Signature
func Verify(secret []byte, timestamp int64, body []byte, sig Signature, now time.Time, tolerance time.Duration) error
func ValidateDestination(ctx context.Context, rawURL string, resolver Resolver, allowPrivate bool) (ResolvedTarget, error)

// Aplicacion: internal/webhooks/application
type WebhookService struct { /* ... */ }
func (s *WebhookService) RegisterEndpoint(ctx context.Context, cmd RegisterEndpointCommand) (Endpoint, string, error) // secreto una sola vez
func (s *WebhookService) ListEndpoints(ctx context.Context, tenantID string) ([]Endpoint, error)
func (s *WebhookService) DeleteEndpoint(ctx context.Context, tenantID, endpointID string) error
func (s *WebhookService) ListDeliveries(ctx context.Context, q ListDeliveriesQuery) (Page[Delivery], error)
func (s *WebhookService) DispatchPending(ctx context.Context, limit int) (DispatchReport, error)

// Puertos de salida
type EndpointStore interface { /* ... */ }
type DeliveryStore interface { /* ... */ }
type Dispatcher interface { Send(ctx context.Context, target ResolvedTarget, req DeliveryRequest) (DispatchResult, error) }
type Resolver interface { LookupIPAddr(ctx context.Context, host string) ([]netip.Addr, error) }

// API HTTP
// GET  /v1/webhooks/endpoints -> 200 {"data":[Endpoint]}
// POST /v1/webhooks/endpoints {url, event_types} -> 201 {endpoint, secret}
// DELETE /v1/webhooks/endpoints/{id} -> 204
// GET  /v1/webhooks/deliveries?endpoint_id=&status=&cursor=&limit= -> 200 pagina
// Cabeceras de entrega: Nexo-Event-Id, Nexo-Event-Type, Nexo-Signature, Nexo-Timestamp

// Esquema SQL
// webhooks_endpoints(id, tenant_id, merchant_id, url, event_types text[], secret_ciphertext bytea, active bool, created_at, deleted_at)
// webhooks_deliveries(id, tenant_id, endpoint_id, event_id, event_type, payload jsonb, status, attempts, next_attempt_at,
//   last_status_code, last_error, created_at, delivered_at, UNIQUE (endpoint_id, event_id))
```

**Tests**

- `internal/webhooks/domain/domain_test.go`: firma valida, cuerpo alterado, timestamp antiguo y tolerancia; `ValidateDestination` rechaza 127.0.0.1, 10.0.0.0/8, 169.254.169.254 y esquemas no HTTPS, y acepta una URL publica valida.
- `tests/integration/webhooks_delivery_test.go` (PostgreSQL + receptor HTTP de prueba): un evento confirmado del outbox crea una entrega por endpoint suscrito; un endpoint que falla tres veces y luego responde 2xx recupera la entrega con el mismo event ID; al agotar intentos queda DEAD; el reinicio del worker retoma pendientes sin perder intentos; una redireccion a red privada se rechaza; un evento revertido no crea entregas.

- [x] Crear las migraciones de endpoints y entregas con la unicidad por endpoint y evento.
- [x] Implementar el dominio de firma, verificacion y validacion de destino con sus pruebas unitarias.
- [x] Implementar `WebhookService` con registro, listado, borrado y despacho de entregas y sus repositorios PostgreSQL.
- [x] Implementar el consumidor de eventos que crea entregas solo para endpoints suscritos y activos.
- [x] Implementar el despachador HTTP con firma, timeouts, reintentos con backoff y jitter, y el worker en `cmd/worker`.
- [x] Exponer los endpoints de endpoints y entregas con errores RFC 9457 y actualizar `contracts/openapi/nexo.yaml`.
- [x] Escribir las pruebas de integracion de firma, recuperacion tras fallos, reinicio, DEAD y SSRF.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Replay auditado, hardening SSRF y observabilidad

Entrega el replay manual auditado, el endurecimiento de la conexion HTTP contra DNS rebinding y respuestas grandes, y las metricas de entregas.

**Contracts**

```go
// API HTTP
// POST /v1/webhooks/deliveries/{id}/replay -> 202 Delivery (roles operator, admin)
// El replay reutiliza el event_id original y registra actor y motivo en identity_audit_records

// internal/webhooks/adapters/httpclient
// Dialer que conecta a la IP validada, CheckRedirect que rechaza redirecciones,
// limite de tamano de respuesta, timeout total y User-Agent nexo-webhooks/1.0

// Metricas
// nexo_webhook_deliveries_pending{endpoint_id}
// nexo_webhook_delivery_attempts_total{status_code}
// nexo_webhook_deliveries_dead{endpoint_id}
// nexo_webhook_delivery_latency_seconds_sum{status_code}
// nexo_webhook_delivery_latency_seconds_count{status_code}
// Las URLs se registran redactadas en logs
```

**Tests**

- `tests/integration/webhooks_delivery_test.go`: el replay crea un nuevo intento con el mismo event ID y deja auditoria; un viewer recibe 403; un dominio que cambia a IP privada despues del registro se rechaza en la entrega; una respuesta mayor que el limite se corta sin agotar memoria; las metricas reflejan reintentos y entregas DEAD.

- [x] Implementar el endpoint de replay con permiso de operator o admin y registro de auditoria.
- [x] Endurecer el cliente HTTP con conexion a IP validada, rechazo de redirecciones, limite de respuesta y timeouts.
- [x] Exponer las metricas de entregas y redactar URLs con parametros sensibles en logs.
- [x] Actualizar `contracts/openapi/nexo.yaml` con el replay y los codigos de error de destino no permitido.
- [x] Escribir las pruebas de integracion de replay, RBAC, DNS rebinding, limite de respuesta y metricas.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

All phases are implemented. Review the change and archive it with `/opsx-archive` (or `/openspec-archive-change`).

Un webhook firmado, reintentado y sin puertas traseras hacia la red privada. 🐢 💨
