# SLI, SLO y error budgets de Nexo

Este documento define los objetivos de fiabilidad observables del sandbox Nexo. Nexo es un motor de orquestacion de pagos simulados para portafolio: no procesa dinero real ni almacena PAN/CVV, y estos SLO no constituyen una declaracion de aptitud para produccion financiera.

Las metricas se exponen en `/v1` mediante `/metrics` en `cmd/api` y, cuando `NEXO_WORKER_METRICS_ADDR` esta configurado, en `cmd/worker`. Prometheus raspa ambos procesos y evalua las reglas versionadas en `deploy/observability/prometheus/rules/nexo.rules.yml`.

## Definiciones generales

- **Ventana de evaluacion rapida**: 5 minutos para paneles y alertas operativas.
- **Ventana de cumplimiento**: ventana movil de 30 dias para disponibilidad y de 7 dias para latencia y finalizacion de pagos.
- **Percentiles**: histogramas Prometheus con buckets explicitos; p50, p95 y p99 se calculan con `histogram_quantile` sobre `*_bucket`.
- **Error budget**: proporcion de eventos permitidos fuera del objetivo dentro de la ventana de cumplimiento. Se consume cuando el SLI cae por debajo del SLO.

## 1. Disponibilidad de la API

| Campo | Valor |
| --- | --- |
| SLI | Proporcion de peticiones HTTP servidas sin error 5xx sobre el total de peticiones HTTP. |
| Consulta | `sum(rate(nexo_http_requests_total{status!~"5.."}[5m])) / sum(rate(nexo_http_requests_total[5m]))` |
| SLO | 99.5% en ventana movil de 30 dias. |
| Error budget | 0.5% de las peticiones, equivalente a 3 h 36 min de indisponibilidad total en 30 dias. |
| Alertas | `NexoBreakerOpen`, `NexoProviderErrorRateHigh` y paneles RED de `payments.json`. |

## 2. Latencia interna de procesamiento

La latencia interna se mide con `nexo_internal_operation_duration_seconds_bucket{operation=...}` y se mantiene separada de la latencia externa de proveedores, que usa `nexo_provider_request_duration_seconds_bucket`.

| Campo | Valor |
| --- | --- |
| SLI | Proporcion de operaciones internas (por ejemplo `ledger.record_capture` y `ledger.record_refund`) con duracion menor o igual a 250 ms. |
| Consulta | `histogram_quantile(0.95, sum by (le) (rate(nexo_internal_operation_duration_seconds_bucket[5m])))` |
| SLO | p95 <= 250 ms en ventana movil de 7 dias para operaciones del ledger. |
| Percentiles | p50, p95 y p99 visibles en Grafana; el objetivo se evalua en p95. |
| Error budget | 5% de las operaciones internas pueden superar 250 ms en la ventana de 7 dias. |
| Alertas | `NexoOutboxLagHigh` cubre el sintoma de acumulacion; la latencia interna se revisa en `providers.json`. |

## 3. Tasa de finalizacion de pagos

| Campo | Valor |
| --- | --- |
| SLI | Proporcion de autorizaciones de proveedor con resultado `SUCCEEDED` sobre el total de autorizaciones, usada como proxy observable de finalizacion en el sandbox. |
| Consulta | `sum(rate(nexo_provider_requests_total{operation="AUTHORIZE",outcome="SUCCEEDED"}[5m])) / sum(rate(nexo_provider_requests_total{operation="AUTHORIZE"}[5m]))` |
| SLO | 98% en ventana movil de 7 dias. |
| Error budget | 2% de las autorizaciones pueden terminar en fallo, error o `UNKNOWN` en la ventana de 7 dias. |
| Operaciones asincronas | `nexo_async_operations_total{outcome="accepted"}` mide las respuestas 202; su evolucion y la recuperacion de `UNKNOWN` se revisan en `outbox.json` y `reconciliation.json`. |
| Alertas | `NexoUnknownPaymentsHigh` y `NexoProviderErrorRateHigh`. |

## 4. Salud operativa del outbox y conciliacion

| Senal | Metrica | Objetivo operativo | Alerta |
| --- | --- | --- | --- |
| Lag del outbox | `nexo_outbox_oldest_age_seconds` | < 60 s | `NexoOutboxLagHigh` (60 s durante 2 min) |
| Backlog del outbox | `nexo_outbox_pending_events` | Sin crecimiento sostenido | Panel `outbox.json` |
| Pagos UNKNOWN | `nexo_unknown_payments_total` | <= 10 intentos pendientes | `NexoUnknownPaymentsHigh` (5 min) |
| Circuit breakers | `nexo_provider_circuit_state` | 0 (cerrado) | `NexoBreakerOpen` (abierto 1 min) |
| Conciliacion | `nexo_reconciliation_discrepancies_open` | 0 abiertas | `NexoReconciliationFailed` (5 min) |

## Presupuesto y gestion de alertas

- Un consumo del 50% del error budget en una ventana corta se revisa con las consultas de este documento y los runbooks enlazados desde cada alerta.
- Las alertas enlazan siempre con un runbook en `docs/runbooks/`; el umbral base esta versionado en `nexo.rules.yml` y puede ajustarse en revision humana sin tocar codigo.
- Los datos de los paneles son metricas de baja cardinalidad: nunca incluyen `payment_id`, `tenant_id` ni `merchant_id` como etiquetas.
- Los logs JSON correlacionados por `trace_id` y `span_id` permiten pasar del panel a la traza en Tempo y a los logs en Loki desde Grafana.
