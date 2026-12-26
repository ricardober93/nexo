---
name: "distributed-observability"
description: "Trazas, metricas RED y financieras, logs y SLOs"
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
last_implementation_at: "2026-12-26T14:43:31Z"
---

# Observabilidad distribuida

## Goal

Instrumentar el sistema con OpenTelemetry para rastrear cada pago de extremo a extremo, medir metricas RED y financieras, emitir logs estructurados sin datos sensibles y operar con SLI, SLO, alertas y runbooks. Al terminar, una transaccion puede seguirse desde la API hasta el proveedor y el ledger.

## Decisions

- Arquitectura hexagonal: la instrumentacion vive en los adaptadores (middleware HTTP, decoradores de repositorio, proveedor y mensajeria) y en `internal/platform/observability`; `domain` y `application` no importan OpenTelemetry.
- SDK de OpenTelemetry con exportador OTLP al colector de Compose; trazas en Tempo, metricas en Prometheus y logs en Loki; se descarta instrumentacion propietaria por servicio.
- Etiquetas de metrica de baja cardinalidad: ruta plantilla, metodo, codigo, proveedor, estado y clase de error; nunca identificadores de pago, tenant o comercio; se descarta etiquetar por identificador.
- Logs JSON con `trace_id` y `span_id` correlacionados y redaccion centralizada; se descartan cuerpos completos de peticiones y cabeceras sensibles.
- El ledger mantiene su latencia interna separada de la latencia de proveedores, y se mide la tasa de operaciones que terminan de forma asincrona; se descarta un unico histograma agregado.
- SLI y SLO documentados en `docs/architecture/slo.md` y reglas de alerta versionadas en `deploy/observability/prometheus/rules`; se descartan dashboards creados solo a mano en la interfaz.
- Out of scope: APM comercial, trazas con parametros de SQL, alertas por SMS y profiling de rendimiento (llega en `performance-engineering`).

## Phases

### Phase 1: Trazas, logs y metricas base

Entrega la instrumentacion OTel de HTTP, proveedores, ledger y mensajeria, los logs JSON redactados y las metricas RED y financieras expuestas para Prometheus.

**Contracts**

```go
// internal/platform/observability
func Setup(ctx context.Context, cfg Config) (shutdown func(context.Context) error, err error)
func Tracer(name string) trace.Tracer
func Redact(v any) any
// Middleware HTTP: extrae e inyecta traceparent, mide rate, errores y duracion, registra logs JSON con request_id

// Metricas Prometheus (sin identificadores de pago, tenant o comercio como etiquetas)
// nexo_http_requests_total{method,route,status}
// nexo_http_request_duration_seconds{method,route}
// nexo_payments_status_total{status}
// nexo_unknown_payments_total{provider}
// nexo_provider_requests_total{provider,operation,outcome,error_class}
// nexo_provider_request_duration_seconds{provider,operation}
// nexo_outbox_pending_events, nexo_outbox_oldest_age_seconds
// nexo_reconciliation_discrepancies_open{provider,type}
// nexo_async_operations_total{outcome}

// Trazas: atributos permitidos tenant_id, payment_id, provider_id y estado; prohibidos secretos y cuerpos
// Exportacion OTLP configurable por OTLP_ENDPOINT; /metrics expone el registro de Prometheus
```

**Tests**

- `internal/platform/observability/tracing_test.go` (exportador en memoria): una autorizacion y captura generan una traza con spans de HTTP, proveedor y asiento contable; el contexto se propaga a traves de un evento publicado y consumido.
- `internal/platform/observability/redaction_test.go`: Authorization, X-API-Key y tokens aparecen redactados en logs y errores.
- `tests/integration/metrics_test.go`: `/metrics` expone las series RED y financieras tras trafico de pagos y ninguna etiqueta contiene identificadores de pago.

- [x] Implementar `internal/platform/observability` con configuracion OTel, exportador OTLP, logs JSON con trace_id y redaccion.
- [x] Anadir middleware HTTP de trazas, metricas RED y logs, y decoradores de traza y metricas en proveedores, ledger, outbox y consumidores.
- [x] Registrar las metricas financieras y de outbox y conciliacion en sus puntos de emision.
- [x] Exponer `/metrics` y la configuracion OTLP en `cmd/api` y `cmd/worker`.
- [x] Escribir las pruebas de traza extremo a extremo, redaccion y metricas sin alta cardinalidad.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

### Phase 2: Stack de Compose, dashboards, alertas, SLO y runbooks

Entrega el colector, Prometheus, Grafana, Loki y Tempo en Compose con datasources y dashboards versionados, reglas de alerta, SLO documentados y runbooks operativos.

**Contracts**

```yaml
# deploy/observability/compose.yaml (incluido desde compose.yaml)
#   otel-collector, prometheus, grafana, loki, tempo
# deploy/observability/grafana/provisioning/datasources/*.yaml y dashboards/*.json
#   dashboards: pagos y estados, proveedores y circuit breakers, outbox y consumidores, conciliacion
# deploy/observability/prometheus/rules/nexo.rules.yml
#   alertas: NexoOutboxLagHigh, NexoUnknownPaymentsHigh, NexoProviderErrorRateHigh, NexoBreakerOpen, NexoReconciliationFailed
# docs/runbooks/outbox-lag.md, unknown-payments.md, provider-down.md, reconciliation-discrepancies.md
# docs/architecture/slo.md: SLI, SLO, ventana, percentil y error budget
```

**Tests**

- `deploy/observability` (pruebas de configuracion): `promtool check rules` valida las alertas y una prueba de reglas con series simuladas dispara cada alerta; Grafana arranca con datasources y dashboards provisionados; una traza generada por la API se consulta en Tempo y una alerta de outbox acumulado aparece con su runbook enlazado.

- [x] Anadir el stack de observabilidad a `compose.yaml` con colector OTLP, Prometheus, Grafana, Loki y Tempo.
- [x] Provisionar datasources y dashboards versionados de pagos, proveedores, outbox y conciliacion.
- [x] Escribir y validar las reglas de alerta con `promtool` y sus pruebas.
- [x] Documentar SLI, SLO y error budgets en `docs/architecture/slo.md`.
- [x] Escribir los runbooks de outbox atascado, pagos UNKNOWN, proveedor caido y discrepancias.
- [x] Escribir las pruebas de configuracion del stack y de las reglas de alerta.
- [x] Verificar typecheck, lint y todas las suites de pruebas con los comandos de verificacion del proyecto, y comprobar el comportamiento de la fase en la app en ejecucion. Corregir los problemas si los hay.

## Next step

Solicitar revision independiente de la propuesta completa y, si aprueba, archivarla y sincronizar la spec principal.

Cada pago deja su rastro y cada alerta su runbook. 🐢 💨
