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
scripts/bench.sh sustained --minutes 60
scripts/bench.sh stress
scripts/profile.sh
```

El script `bench.sh`:

1. Reinicia el proyecto Compose `nexo-bench` y levanta PostgreSQL, Kafka, simuladores, API, worker y Prometheus.
2. Ejecuta el escenario k6 indicado (`baseline.js`, `sustained.js` o `stress.js`) con exportacion de resumen.
3. Verifica las invariantes financieras contra la API y los extractos de los simuladores con `tests/performance/cmd/benchverify`.
4. Consulta Prometheus para la latencia interna, la latencia de proveedores, CPU, memoria, GC, conexiones SQL y lag del outbox.
5. Genera un reporte Markdown y su JSON de entrada en `docs/benchmarks/reports/<escenario>-<timestamp>.md` y `.json` con `tests/performance/cmd/benchreport`.

Variables utiles por escenario:

- `baseline`: `VUS` (por defecto `2`), `DURATION` (por defecto `15s`), `THINK_TIME` en segundos (por defecto `0.5`) y `PROM_RANGE` (por defecto `2m`).
- `sustained`: `--minutes N` o `MINUTES` (por defecto `60`), `VUS` (por defecto `1`), `THINK_TIME` (por defecto `1`) y `PROM_RANGE` (por defecto `(N+1)m`).
- `stress`: `THINK_TIME` (por defecto `0.05`), `STRESS_STAGES` como JSON de etapas k6 y `PROM_RANGE` (por defecto `3m`). La rampa por defecto es 5 VUs 30s, 15 VUs 30s, 30 VUs 30s y bajada 20s.
- `VERIFY_TIMEOUT`: tiempo maximo para verificar invariantes al final (por defecto `10m`).
- `NEXO_RATE_LIMIT_REQUESTS`: limite de tasa por tenant del stack de benchmarks (por defecto `600000`, frente a `600` del stack normal) para no medir el limitador en lugar de la capacidad del sistema; se registra en la configuracion del reporte. El verificador de invariantes reintenta respuestas `429` respetando `Retry-After`.

`stress.js` no define umbrales que hagan fallar la ejecucion por degradacion esperada: registra el punto de degradacion con la metrica `degradation_vus` (VUs activos cuando una respuesta es 5xx/429 o supera 2000 ms) y `bench.sh` lo publica en el reporte. Las invariantes financieras se siguen verificando y una violacion hace fallar la ejecucion.

Para comparar antes y despues de una optimizacion, se pasa el JSON de una ejecucion anterior:

```bash
NEXO_BENCH_COMPARE_BEFORE=docs/benchmarks/reports/baseline-<antes>.json \
NEXO_BENCH_OPTIMIZATION="descripcion de la optimizacion" \
scripts/bench.sh baseline
```

El stack queda levantado para inspeccion; se detiene con `docker compose -p nexo-bench down -v`.

## Perfilado

`scripts/profile.sh` ejecuta carga con `baseline.js`, captura perfiles de CPU (10 s), heap y goroutines desde `/debug/pprof` y consulta Prometheus para CPU, memoria, GC, conexiones SQL y lag del outbox. Escribe los perfiles `.pprof`, los resumenes `*-top.txt` generados con `go tool pprof` y un `README.md` en `docs/benchmarks/profiles/<timestamp>/`.

El servidor pprof solo se activa cuando `NEXO_PROFILE_ADDR` no esta vacio; `profile.sh` lo fija en `0.0.0.0:6060` dentro del stack local `nexo-bench` y lo publica en `127.0.0.1:26060`. No debe exponerse en entornos compartidos ni de produccion. El stack queda levantado con pprof habilitado localmente; se detiene con `docker compose -p nexo-bench down -v`.

## Resultados publicados

Todas las ejecuciones siguientes se hicieron en un Apple M1 Pro (10 CPUs, 16 GB RAM), macOS (Darwin 27.2.0), Go 1.27.5, k6 v2.4.0 y Docker sobre Colima. Cada reporte enlazado incluye hardware, version, configuracion y fecha, y su JSON de entrada correspondiente.

### Linea base

| Ejecucion | Commit | Throughput | e2e p50 / p95 / p99 | Errores | Interna p95 | Externa p95 | CPU | RAM | GC | SQL | Outbox max / antiguedad | Invariantes (pagos / asientos / ops externas) |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Pre-optimizacion ([reporte](reports/baseline-20261226T213714Z.md)) | `6feeaf0` | 18.41 req/s | 6.32 / 21.00 / 26.35 ms | 0.0000 | 4.75 ms | 9.50 ms | 1.51 s | 21.88 MB | 21 | 1 | 6 / 0.89 s | 56 / 56 / 112 |
| Post-optimizacion ([reporte](reports/baseline-20261226T215943Z.md)) | `6fb93d9` | 18.61 req/s | 6.12 / 18.53 / 37.34 ms | 0.0000 | 4.75 ms | 9.50 ms | 1.44 s | 18.13 MB | 21 | 1 | 6 / 1.00 s | 56 / 56 / 112 |

La linea base usa 2 VUs con 0.5 s de pausa por iteracion, por lo que el throughput esta limitado por el tiempo de pensamiento y no mide la capacidad maxima. Las diferencias entre ambas ejecuciones estan dentro del ruido de una corrida corta y no demuestran por si solas el efecto de la optimizacion. La ejecucion previa uso el limite de tasa por defecto (600) y la posterior `NEXO_RATE_LIMIT_REQUESTS=600000`; con 281 solicitudes el limite no fue restrictivo en ninguna de las dos.

### Carga sostenida de 60 minutos

([Reporte](reports/sustained-20261226T230026Z.md), commit `7736654`.) 1 VU durante 60 minutos completos con 1 s de pausa por iteracion:

- 3,436 iteraciones y 17,177 solicitudes HTTP; 4.77 req/s; tasa de errores 0.000058 (1 solicitud fallida de 17,177 y 1 fallo de creacion de 3,436 checks; umbrales de k6 cumplidos con checks 99.99%).
- Latencia extremo a extremo p50 7.28 ms, p95 21.92 ms, p99 28.24 ms (maxima 773.46 ms); interna p50 2.52 ms, p95 4.78 ms, p99 4.98 ms; externa p50 5.01 ms, p95 9.53 ms, p99 9.93 ms.
- CPU 169.95 s, memoria 22.63 MB, GC 1221 ciclos, conexiones SQL maximas 3.
- Outbox pendientes maximos 2 con antiguedad maxima 1.04 s; el worker sostuvo el ritmo durante toda la ventana.
- Invariantes cumplidas: 3,435 pagos, 3,435 asientos y 6,870 operaciones externas verificadas.

La ventana completa de 60 minutos se ejecuto con 1 VU y 4.77 req/s; no es una prueba de capacidad maxima. El reporte mantiene los objetivos de laboratorio etiquetados como referencia y solo publica los valores medidos.

### Estres

([Reporte](reports/stress-20261226T215541Z.md), commit `c203f0d`.) Rampa de 5, 15 y 30 VUs (30 s por escalon, bajada de 20 s, 110 s en total) con 0.05 s de pausa:

- 12,420 iteraciones y 62,101 solicitudes HTTP; 564.21 req/s; errores 0.0000.
- Latencia extremo a extremo p50 7.37 ms, p95 36.48 ms, p99 63.07 ms; interna p95 4.93 ms; externa p95 9.53 ms.
- CPU 195.19 s, memoria 26.38 MB, GC 1615 ciclos, conexiones SQL maximas 6.
- Outbox pendientes maximos 16,432 con antiguedad maxima 113.54 s.
- Invariantes cumplidas: 12,420 pagos, 12,420 asientos y 24,840 operaciones externas verificadas.
- Punto de degradacion HTTP: sin respuestas 5xx/429 ni latencias mayores a 2000 ms hasta 30 VUs. El primer cuello de botella observado fue asincrono: el backlog del outbox crecio hasta 16,432 eventos con 113.54 s de antiguedad, por lo que el worker no sostuvo el ritmo de la API bajo esa carga.

La primera ejecucion de estres con el limite de tasa por defecto (600) agoto el token bucket y el verificador de invariantes recibio `429`; se corrigio subiendo `NEXO_RATE_LIMIT_REQUESTS` en el stack de benchmarks (registrado en la configuracion de cada reporte), anadiendo reintentos con `Retry-After` en el verificador y evitando el bucle sin pausa de k6 tras un fallo de creacion. Ese reporte fallido no se publica.

### Optimizacion: hash canonico de payload idempotente

`CanonicalPayloadHash` se midio con `go test -bench=BenchmarkCanonicalPayloadHash` en el mismo equipo:

| Medicion | ns/op | B/op | allocs/op |
| --- | --- | --- | --- |
| Antes (commit `6feeaf0`) | 3084 | 2085 | 42 |
| Despues (commit `6fb93d9`) | 420.4 | 240 | 3 |

La optimizacion anade un fast-path tipado para `createPaymentPayload`, `refundPayload` y `authorizePayload`, con los campos ordenados lexicograficamente por clave JSON, y conserva el camino generico para cualquier otro payload. Una prueba compara el hash del fast-path con el camino generico, incluyendo escapes `<&>` y enteros mayores que `2^53`. El reporte de linea base post-optimizacion incluye la seccion comparativa generada por `bench.sh`; como la linea base esta limitada por el tiempo de pensamiento, la evidencia directa de la mejora es el benchmark aislado.

Otros benchmarks de Go medidos tras la optimizacion (Apple M1 Pro):

- `BenchmarkNewMoney`: 8.355 ns/op, 0 B/op, 0 allocs/op.
- `BenchmarkPaymentAuthorizationCaptureLifecycle`: 42.82 ns/op, 0 B/op, 0 allocs/op.
- `BenchmarkPaymentRefundReservation`: 115.9 ns/op, 0 B/op, 0 allocs/op.
- `BenchmarkNewJournalEntryCaptureWithFee`: 180.4 ns/op, 224 B/op, 1 alloc/op.

### Perfilado

([Perfil](profiles/20261226T215754Z/README.md), commit `c203f0d`.) Carga de 4 VUs durante 30 s con 0.1 s de pausa: 932 iteraciones, 4,661 solicitudes HTTP (154.96 req/s), 0% de errores. Recursos observados: CPU 4.54 s, memoria 26.45 MB, GC 55.51 ciclos, conexiones SQL maximas 4, outbox pendientes maximos 113 con antiguedad maxima 2.20 s.

- `cpu-top.txt`: 10 s de perfil con 2.01 s de muestras (20.10% de un CPU); el 35.82% del tiempo plano esta en `Syscall6` y el 15.92% en `runtime.futex`, consistente con una carga ligera dominada por E/S y espera de red.
- `heap-top.txt`: 6.39 MB en uso; las mayores contribuciones son buffers de `pprof`, `runtime.mallocgc`, cache de sentencias de `pgx`, `strings.Replacer` y decodificacion de Kafka.
- `goroutine-top.txt`: 20 goroutines, 17 en `runtime.gopark` (espera de red, pool de PostgreSQL y lectores de Kafka).

## Limitaciones

- Los objetivos de laboratorio (500 req/s, p95 interno menor a 200 ms, 60 minutos y 90% de cobertura) siguen etiquetados como objetivos de referencia en los reportes; solo se publican los valores medidos. La ventana sostenida de 60 minutos se ejecuto completa, pero con 1 VU y 4.77 req/s, no como prueba de capacidad maxima.
- Los escenarios locales usan proveedores simulados sincronicos: las respuestas `202` y la tasa de finalizacion asincrona no se ejercitan (aceptadas y completadas son 0 en estas corridas); el flujo k6 las soporta si un proveedor responde de forma asincrona.
- El estres llega hasta 30 VUs y no encontro degradacion HTTP; si expuso backlog en el outbox. No se optimizo el worker ni se probaron cargas mayores.
- El perfilado con pprof solo se habilita en el stack local de benchmarks mediante `NEXO_PROFILE_ADDR`; no se expone en otros entornos.
- Los numeros corresponden a un portatil con Docker sobre Colima y no son extrapolables a otro hardware ni a produccion.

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
