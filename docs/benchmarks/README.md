# Benchmarks y pruebas de carga

Metodologia reproducible para medir el rendimiento de Nexo con k6, benchmarks de Go, perfilado con pprof y verificacion de invariantes financieras al finalizar cada ejecucion. Solo se publican resultados reales con fecha, hardware, version y configuracion.

## Requisitos

- Go 1.27 o superior.
- Docker y Docker Compose.
- `k6` v2.4.0 o superior en `PATH` (soporte nativo de TypeScript).
- `jq` y `curl`.

## Entorno de referencia

El entorno de laboratorio recomendado es un equipo local o runner con Docker, PostgreSQL 17-alpine, Kafka 7.5.0 y los tres simuladores de proveedores del `compose.yaml`. Cada ejecucion registra en el reporte el modelo de CPU, numero de CPUs, memoria RAM, sistema operativo, version de Go, commit y version de k6.

El stack de benchmarks usa el proyecto Compose `nexo-bench` con puertos alternativos para no interferir con otros stacks locales:

| Servicio | Puerto por defecto |
| --- | --- |
| API | `28080` |
| PostgreSQL | `25432` |
| Kafka | `29092` |
| Proveedores `alpha-pay`, `beta-pay`, `gamma-pay` | `28081`, `28082`, `28083` |
| Prometheus | `29090` |

Se pueden sobreescribir con `NEXO_API_PORT`, `NEXO_POSTGRES_PORT`, `NEXO_KAFKA_PORT`, `NEXO_PROVIDER_ALPHA_PORT`, `NEXO_PROVIDER_BETA_PORT`, `NEXO_PROVIDER_GAMMA_PORT` y `NEXO_PROMETHEUS_PORT`.

## Ejecucion

```bash
scripts/bench.sh baseline
```

El script:

1. Reinicia el proyecto Compose `nexo-bench` y levanta PostgreSQL, Kafka, simuladores, API, worker y Prometheus.
2. Ejecuta el escenario k6 `tests/performance/k6/scenarios/baseline.js` con exportacion de resumen.
3. Verifica las invariantes financieras contra la API y los extractos de los simuladores con `tests/performance/cmd/benchverify`.
4. Consulta Prometheus para la latencia interna, la latencia de proveedores, CPU, memoria, GC, conexiones SQL y lag del outbox.
5. Genera un reporte Markdown en `docs/benchmarks/reports/baseline-<timestamp>.md` con `tests/performance/cmd/benchreport`.

Variables utiles: `VUS` (por defecto `2`), `DURATION` (por defecto `15s`), `THINK_TIME` en segundos (por defecto `0.5`) y `PROM_RANGE` (por defecto `2m`). El stack queda levantado para inspeccion; se detiene con `docker compose -p nexo-bench down -v`.

## Benchmarks de Go

```bash
go test -run '^$' -bench=. -benchmem \
  ./internal/payments/domain \
  ./internal/payments/application \
  ./internal/ledger/domain
```

Miden validacion de dinero, ciclo de autorizacion y captura, reserva y liquidacion de reembolso, hash canonico de payload idempotente y creacion de asientos contables con comision.

## Separacion de latencias

- **Latencia extremo a extremo:** `http_req_duration` de k6 sobre la API HTTP.
- **Latencia interna:** histograma `nexo_internal_operation_duration_seconds` de la API, que mide el procesamiento interno sin incluir la espera del proveedor.
- **Latencia externa:** histograma `nexo_provider_request_duration_seconds`, que mide las llamadas a los proveedores simulados.
- **Operaciones asincronas:** k6 registra las respuestas `202` (`async_accepted`), las que alcanzan un estado definitivo (`async_completed`) y el tiempo hasta ese estado (`async_completion_time`).

## Invariantes financieras

Al finalizar la carga, `tests/chaos/harness` verifica mediante la API y los extractos de los simuladores que no haya cobros duplicados, que los asientos esten balanceados, que ningun pago confirmado carezca de asiento de captura y que las referencias externas sean coherentes. Una violacion deja el reporte como no publicable y el script termina con error.

## Objetivos de laboratorio

Los objetivos de 500 solicitudes por segundo, p95 interno menor a 200 ms, 60 minutos de carga sostenida y 90% de cobertura de dominio son metas de laboratorio. Los reportes los etiquetan como objetivos de referencia y solo se presentan como resultados cuando una ejecucion real los alcanza.
