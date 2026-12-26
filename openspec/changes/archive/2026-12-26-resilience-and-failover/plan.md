---
name: "resilience-and-failover"
description: "Deadlines, circuit breakers, bulkheads y failover seguro"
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
last_implementation_at: "2026-12-26T09:23:08Z"
---

# Resiliencia y failover seguro

## Goal

Mantener el servicio estable y evitar cobros duplicados cuando un proveedor falla o tarda: deadlines, reintentos acotados, circuit breakers y bulkheads por proveedor, failover solo sin efecto confirmado y recuperacion de resultados inciertos consultando al proveedor.

## Decisions

- Arquitectura hexagonal: la resiliencia es un decorador del adaptador de salida alrededor de `providers.Gateway`; `domain` y `application` no importan tipos de circuit breaker ni de reintentos.
- La resiliencia vive en `internal/platform/resilience` como primitivas genericas y se compone alrededor de cada `providers.Gateway`; el dominio no conoce circuit breakers ni reintentos.
- Los fallos de red se inyectan con los modos del simulador (`UNAVAILABLE`, `DROP_RESPONSE`, `LATENCY`) en lugar de Toxiproxy para no introducir una dependencia nueva; Toxiproxy queda para `chaos-engineering`.
- El deadline de cada operacion deriva del contexto de la solicitud y de la configuracion del proveedor; se descarta un timeout global unico.
- Solo se reintentan errores `NO_EFFECT`; nunca `UNKNOWN_OUTCOME` ni `DEFINITIVE_FAILURE`; maximo configurable de intentos con backoff exponencial y jitter completo dentro del deadline.
- Circuit breaker por proveedor con estados cerrado, abierto y semiabierto, y bulkhead por proveedor con semaforo acotado; se descarta encolar trabajo sin limite.
- El failover recorre los proveedores del ranking de ruteo solo tras `NO_EFFECT` confirmado y registra un intento por proveedor probado; se descarta failover tras timeout o respuesta perdida.
- La recuperacion de UNKNOWN consulta `GetStatus` en el mismo proveedor con la misma clave desde el worker; se descarta reenviar la operacion original.
- Un `NOT_FOUND` confirmado por el proveedor cierra el intento y el pago como `FAILED` (coherente con `payment-reconciliation` y con el estado terminal de `payment-domain-core`); reintentar exige un pago nuevo y nunca reabre un pago fallido.
- Out of scope: service mesh, presupuestos de reintento entre procesos, rate limiting por proveedor y experimentos de caos automatizados (llegan en `chaos-engineering`).

## Phases

### Phase 1: Resiliencia en llamadas a proveedor

Entrega deadlines, reintentos acotados, circuit breaker, bulkhead y failover seguro en la autorizacion, con intentos registrados por proveedor y rechazo rapido cuando un proveedor no esta sano.

**Contracts**

```go
// internal/platform/resilience
type BreakerConfig struct { FailureThreshold int; OpenFor time.Duration; HalfOpenMaxCalls int }
type BulkheadConfig struct { MaxConcurrent int; MaxWait time.Duration }
type RetryConfig struct { MaxAttempts int; BaseDelay, MaxDelay time.Duration }
type Guard struct { /* ... */ }
func (g *Guard) Execute(ctx context.Context, providerID string, fn func(ctx context.Context) (providers.OperationResult, error)) (providers.OperationResult, error)
func (g *Guard) Snapshot(providerID string) ProviderHealth
type ProviderHealth struct { State string; Healthy bool; InFlight int; SuccessRate float64; LatencyP95Ms int }

// Aplicacion: internal/payments/application
// AuthorizePayment recorre decision.Ranked mientras el fallo sea NO_EFFECT:
// crea un intento por proveedor probado, se detiene en exito, rechazo definitivo o resultado incierto
func (s *PaymentService) AuthorizePayment(ctx context.Context, cmd AuthorizePaymentCommand) (PaymentIntent, error)

// Config
// provider.timeout_ms, provider.retry.max_attempts, provider.retry.base_delay_ms, provider.retry.max_delay_ms,
// provider.breaker.failure_threshold, provider.breaker.open_for_ms, provider.bulkhead.max_concurrent, provider.bulkhead.max_wait_ms
```

**Tests**

- `internal/platform/resilience/guard_test.go`: el circuit breaker abre tras el umbral, rechaza mientras esta abierto, pasa a semiabierto y cierra tras un exito; el bulkhead limita la concurrencia y respeta el deadline; los reintentos solo ocurren con `NO_EFFECT` y respetan el maximo y el deadline.
- `tests/integration/resilience_failover_test.go` (Testcontainers + simuladores con fallos `UNAVAILABLE`, `DROP_RESPONSE` y `LATENCY`): proveedor caido antes de ejecutar hace failover al siguiente del ranking con dos intentos registrados; timeout tras enviar deja UNKNOWN sin failover; circuit breaker abierto rechaza rapido sin llamar al proveedor; el bulkhead mantiene acotada la concurrencia.

- [x] Implementar `internal/platform/resilience` con circuit breaker, bulkhead, politica de reintentos con jitter y deadline, y sus pruebas unitarias.
- [x] Envolver cada `providers.Gateway` del registro con el decorador de resiliencia y exponer `Snapshot` como `HealthSource` para ruteo.
- [x] Cambiar `AuthorizePayment` para iterar el ranking de ruteo solo ante errores `NO_EFFECT` y registrar un intento por proveedor probado.
- [x] Anadir la configuracion de timeouts, reintentos, breaker y bulkhead a `cmd/api` y `compose.yaml`.
- [x] Exponer las metricas basicas de estado del breaker y llamadas rechazadas para que las consuma observabilidad.
- [x] Escribir las pruebas de integracion de failover seguro, resultado incierto, circuit breaker y bulkhead con Testcontainers y simuladores de fallos.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Recuperacion de UNKNOWN y apagado ordenado

Entrega el worker que resuelve pagos UNKNOWN consultando el estado en el proveedor con la misma clave, y el apagado ordenado que deja recuperables las operaciones en curso.

**Contracts**

```go
// Aplicacion: internal/payments/application
type RecoveryService struct { /* ... */ }
func (s *RecoveryService) ResolveUnknown(ctx context.Context, limit int) (RecoveryReport, error)
type RecoveryReport struct { Scanned, Resolved, StillUnknown int }

// internal/platform/httpserver
type Server struct { /* ... */ }
func (s *Server) Run(ctx context.Context) error // deja de aceptar, espera en curso hasta shutdown.timeout_ms y cierra conexiones

// Config
// shutdown.timeout_ms, recovery.interval_ms, recovery.batch_size, workers.max_goroutines
```

**Tests**

- `tests/integration/recovery_unknown_test.go`: proveedor procesa y pierde la respuesta, el pago queda UNKNOWN, el worker consulta estado y lo pasa a AUTHORIZED con una sola autorizacion externa; si el proveedor confirma que no proceso, el pago pasa a FAILED y puede reintentarse; dos workers concurrentes no duplican la resolucion.
- `internal/platform/httpserver/server_test.go`: el apagado deja de aceptar solicitudes, termina las peticiones en curso dentro del plazo y no deja goroutines colgadas.

- [x] Implementar `RecoveryService.ResolveUnknown` reutilizando el lease y la consulta `GetStatus` de la idempotencia.
- [x] Conectar la recuperacion periodica en `cmd/worker` con limite de goroutines y apagado ordenado.
- [x] Implementar el apagado ordenado de `cmd/api` y `cmd/worker` con el plazo configurable y la cancelacion de trabajos en curso.
- [x] Anadir la configuracion de recuperacion y apagado a `compose.yaml`.
- [x] Escribir las pruebas de integracion de recuperacion de UNKNOWN y de apagado ordenado con Testcontainers.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Solicitar revision independiente de la propuesta completa y, si aprueba, archivarla y sincronizar la spec principal.

Si el proveedor tropieza, el cobro no se duplica: se investiga, se consulta y se resuelve. 🐢 💨
